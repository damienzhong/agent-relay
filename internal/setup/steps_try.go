package setup

import (
	"context"
	"database/sql"
	"encoding/base64"
	"strconv"
	"sync"
	"time"

	"github.com/skip2/go-qrcode"
)

// The third screen 「发消息试试」 of a FirstContact channel (Lark): the
// owner's first message is a real task. The page shows how to open the
// private chat (a QR code of the applink, 「打开电脑上的 Lark」), two
// sentences to copy, and the progress: received → 「是我」 → working → done.
// The binding is stored when the owner confirmed on the phone and, unless
// the phone's tap is enough (Candidate.Auto), on this page too; the line
// switches in by itself once the verification (the same exchange) and the
// AI helper's real-run check passed, and the message goes to the
// scheduler.

// bindMu makes the automatic binding of a first message happen once.
var bindMu sync.Mutex

// ContactView is the third screen's data.
type ContactView struct {
	Mode      string     `json:"mode"` // "contact"
	Link      string     `json:"link,omitempty"`
	QR        string     `json:"qr,omitempty"` // data URL of the link's QR code
	Bot       string     `json:"bot,omitempty"`
	LarkApp   bool       `json:"lark_app"` // Lark is installed on this Mac
	Says      []string   `json:"says"`
	Candidate *Candidate `json:"candidate,omitempty"`
	// Phase: wait (no message yet), got (a message, 「是我」 not tapped),
	// confirm (waiting for the page's 「是我」 or the phone's), bound (the
	// binding is stored: waiting for the card and the AI helper's check).
	Phase string `json:"phase"`
	// Checking: the AI helper's real-run check has not passed yet; the
	// first task waits for it (R3.6).
	Checking bool   `json:"checking,omitempty"`
	CheckErr string `json:"check_err,omitempty"`
}

func qrData(link string) string {
	png, err := qrcode.Encode(link, qrcode.Medium, 256)
	if err != nil {
		return ""
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
}

// says are two first messages to copy, by the kind of the folder (R3.1).
func (s *Service) says(ctx context.Context, exec string) []string {
	ws, _ := s.Workspaces(ctx, exec)
	if len(ws) > 0 && ws[0].Folders[0].Kind == KindGit {
		return []string{"看看这个项目是做什么的，用三句话告诉我", "找找最近一次提交里有没有明显的问题"}
	}
	return []string{"把这个文件夹里的文件列个清单，每个写一句是什么", "挑一份最新的文档，整理成三条要点"}
}

func (s *Service) contactView(ctx context.Context, f Flow, fc FirstContact) *ContactView {
	cv := &ContactView{Mode: "contact", Says: s.says(ctx, f.Executor), Phase: "wait"}
	if link, name, ok := fc.OpenChat(ctx); ok {
		cv.Link, cv.Bot, cv.QR = link, name, qrData(link)
	}
	im, _, _ := s.envDetections()
	cv.LarkApp = im.Lark
	return cv
}

// viewContact: no binding yet.
func (s *Service) viewContact(ctx context.Context, v StepView, f Flow, fc FirstContact) StepView {
	cv := s.contactView(ctx, f, fc)
	p := s.chans[f.Channel]
	c, _ := p.Candidate(ctx)
	cv.Candidate = c
	label := [][2]string{{"message", "收到你的消息"}, {"confirm", "确认是你本人"}}
	r := Result{At: s.nowMs(), Items: chain(label, 0, Waiting, "")}
	switch {
	case c == nil:
	case c.Phone && c.Auto:
		cv.Phase = "bound"
		bindMu.Lock()
		if again, _ := p.Candidate(ctx); again != nil && again.Phone && again.Auto {
			if err := s.confirmBinding(ctx, f.Channel); err != nil {
				s.logf("first message binding: %v", err)
			}
		}
		bindMu.Unlock()
		r.Items = chain(label, 2, Pass, "")
	case c.Phone:
		cv.Phase = "confirm"
		r.Items = chain(label, 1, Waiting, "")
	default:
		cv.Phase = "got"
		r.Items = chain(label, 1, Waiting, "")
	}
	if c != nil && c.Fail != nil && cv.Phase != "bound" {
		r.Items = []Item{{ID: label[0][0], Label: label[0][1], Status: Pass}, *c.Fail}
	}
	v.Widget, v.Data, v.Result = "try", cv, &r
	v.Check = ""
	// The page keeps following the phone: once the binding is stored, the
	// next request goes on to viewContactBound, which switches the line in
	// and hands the first message over. With every item passed the result
	// alone would not keep the page refreshing.
	v.follow = true
	return finish(v)
}

// viewContactBound: the binding is stored; the card's update and the AI
// helper's check finish the setup.
func (s *Service) viewContactBound(ctx context.Context, v StepView, f Flow, fc FirstContact, d *Line) StepView {
	cv := s.contactView(ctx, f, fc)
	cv.Phase = "bound"
	s.mu.Lock()
	t := s.trials[d.ID]
	s.mu.Unlock()
	if t == nil {
		c, err := s.chans[f.Channel].StartVerify(ctx, d.BindingID)
		if err != nil {
			s.logf("start verification: %v", err)
			v.Block = "现在开始不了，稍后再试"
			return finish(v)
		}
		t = &trial{challenge: c}
		s.mu.Lock()
		s.trials[d.ID] = t
		s.mu.Unlock()
		_, _ = s.setLineState(ctx, d.ID, StateWaiting, StateDraft, StateWaiting, StateVerifying)
		_ = s.forget(stepTest)
		v.Result = nil
		_ = s.Check(stepTest)
		v.Running = true
	}
	ready := false
	if d.ProfileID != 0 {
		ready, _ = s.kindsVerified(ctx, d.ProfileID)
	}
	if !ready {
		cv.Checking = true
		if r, ok := s.lastResult(stepRunCheck); ok && !s.isRunning(stepRunCheck) {
			if f := withFixes(r, d.Executor).Failure(); f != nil && f.Fix != nil {
				cv.CheckErr = f.Fix.Title + "：" + f.Fix.Text
			}
		}
	}
	passed := v.Result != nil && v.Result.Passed()
	if passed && ready {
		if err := s.seen(ctx); err != nil {
			s.logf("switch the line in: %v", err)
		} else {
			fc.Activated(ctx, d.BindingID)
			_ = s.ack(firstAck(d.BindingID))
			v.Done = true
		}
	}
	v.Widget, v.Data, v.Check = "try", cv, ""
	// Until the line switched in (the card's update, the AI helper's check)
	// the page keeps asking: switching in happens on a request.
	v.follow = !v.Done
	return finish(v)
}

// firstAck records when bindingID's line switched in from the third
// screen: its first task is the first round from then on.
func firstAck(bindingID int64) string { return "first/" + strconv.FormatInt(bindingID, 10) }

// FirstTask is the first task's progress on the third screen.
type FirstTask struct {
	State string `json:"state"` // "", queued, running, waiting_approval, done, not_done, needs_owner
	Title string `json:"title,omitempty"`
	// Started: the AI helper began on it. A task refused before that (for
	// example by Kiro files not let run) ends not_done without starting.
	Started bool `json:"started,omitempty"`
	// Code is the last run's error code, empty when it had none.
	Code string `json:"code,omitempty"`
}

// firstTask is the progress of the task the third screen started.
func (s *Service) firstTask(ctx context.Context, bindingID int64) *FirstTask {
	var at int64
	s.state.read(func(p *persisted) { at = p.Acks[firstAck(bindingID)] })
	if at == 0 {
		return nil
	}
	ft := &FirstTask{}
	r, err := s.tasks.FirstRound(ctx, bindingID, time.UnixMilli(at).Add(-time.Minute))
	if err == nil && r != nil {
		ft.State, ft.Title, ft.Started = r.State, r.Title, !r.StartedAt.IsZero()
		var code sql.NullString
		if s.db.QueryRowContext(ctx, `SELECT error_code FROM run WHERE round_id = ? ORDER BY id DESC LIMIT 1`, r.RoundID).Scan(&code) == nil {
			ft.Code = code.String
		}
	}
	return ft
}
