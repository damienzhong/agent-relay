package wt

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"time"
)

// A write from this Mac (the IDE's AI) is asked in three places at once:
// the dialog on this Mac, a card in the notification chat (AskPhone) and
// the console's 等你处理. The first answer counts; the dialog goes away
// then, and the chat hears how it ended when it was not answered there.
// Nobody answering in IDEWait is a no.

type pendingWrite struct {
	w     Write
	since time.Time
	done  chan answer // one answer, from the chat or the console
}

type answer struct {
	ok  bool
	via string // "phone", "console"
}

// PendingWrite is a write waiting for the owner, as the console shows it.
type PendingWrite struct {
	ID      int64  `json:"id"`
	Site    string `json:"site"`
	Name    string `json:"name"`
	Env     string `json:"env"`
	Summary string `json:"summary"` // what the dialog shows: the request as it will be sent
	Since   int64  `json:"since"`   // ms
}

// Writes are the writes from this Mac waiting for the owner, oldest first.
func (s *Service) Writes() []PendingWrite {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []PendingWrite{}
	for id, p := range s.writes {
		out = append(out, PendingWrite{ID: id, Site: p.w.Site.ID, Name: p.w.Site.Name, Env: p.w.Site.Env,
			Summary: strings.TrimPrefix(p.w.Summary(), ConfirmPrefix), Since: p.since.UnixMilli()})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// DecideWrite is the owner's answer to write id from the chat (via
// "phone") or the console; it says what happened, in words for the owner.
func (s *Service) DecideWrite(id int64, ok bool, via string) string {
	s.mu.Lock()
	p := s.writes[id]
	if p != nil {
		delete(s.writes, id)
	}
	s.mu.Unlock()
	if p == nil {
		return fmt.Sprintf("这个确认（%d）已经处理过了，或者等了 %s 没人点、按不允许处理了。", id, minutes(IDEWait))
	}
	p.done <- answer{ok: ok, via: via}
	if ok {
		return "已允许，AgentRelay 会把这个请求发出去：" + writeLine(p.w)
	}
	return "已拒绝，这个请求不会发出去：" + writeLine(p.w)
}

func writeLine(w Write) string {
	return w.Site.Name + "（" + w.Site.ID + "）" + w.Method + " " + w.URL
}

func minutes(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%d 分钟", int(d.Round(time.Minute).Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Seconds()))
}

// askEverywhere asks about w on this Mac, in the notification chat and
// in the console, and returns the first answer.
func (s *Service) askEverywhere(ctx context.Context, c Caller, w Write) Verdict {
	p := &pendingWrite{w: w, since: time.Now(), done: make(chan answer, 1)}
	s.mu.Lock()
	if s.writes == nil {
		s.writes = map[int64]*pendingWrite{}
	}
	s.lastWrite++
	id := s.lastWrite
	s.writes[id] = p
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.writes, id)
		s.mu.Unlock()
	}()
	wctx, cancel := context.WithTimeout(ctx, IDEWait)
	defer cancel()
	mac := make(chan Verdict, 1)
	if s.cfg.Confirm != nil {
		go func() { mac <- s.cfg.Confirm(wctx, c, w) }()
	}
	phone := s.cfg.AskPhone != nil && s.cfg.AskPhone(ctx, id, w)
	tell := func(text string) {
		if phone && s.cfg.TellPhone != nil {
			go s.cfg.TellPhone(context.WithoutCancel(ctx), text)
		}
	}
	for {
		select {
		case v := <-mac:
			if v.NotShown && (phone || s.cfg.Confirm == nil) {
				mac = nil // the chat or the console may still answer
				continue
			}
			// Answered on this Mac first: the card in the chat is void now.
			s.mu.Lock()
			delete(s.writes, id)
			s.mu.Unlock()
			select {
			case a := <-p.done: // answered elsewhere at the same moment: that one counts
				return answered(a)
			default:
			}
			switch {
			case v.OK:
				tell("电脑上点了「允许」，请求已发出：" + writeLine(w) + "。手机上那张确认不用再点了。")
			case v.TimedOut:
				v.Why = "主人在 " + minutes(IDEWait) + "内没有点（电脑上和手机上都没有），按不允许处理"
				tell(minutes(IDEWait) + "内没人点，按不允许处理，请求没有发：" + writeLine(w) + "。")
			default:
				tell("电脑上点了「不允许」，请求没有发：" + writeLine(w) + "。手机上那张确认不用再点了。")
			}
			return v
		case a := <-p.done:
			cancel() // the dialog goes away
			if a.via == "console" {
				word := "不允许"
				if a.ok {
					word = "允许"
				}
				tell("在控制台点了「" + word + "」：" + writeLine(w) + "。手机上那张确认不用再点了。")
			}
			return answered(a)
		case <-wctx.Done():
			if ctx.Err() != nil {
				return Verdict{Why: "AI 已经不等了"}
			}
			tell(minutes(IDEWait) + "内没人点，按不允许处理，请求没有发：" + writeLine(w) + "。")
			return Verdict{TimedOut: true, Why: "主人在 " + minutes(IDEWait) + "内没有点（电脑上和手机上都没有），按不允许处理"}
		}
	}
}

func answered(a answer) Verdict {
	where := map[string]string{"phone": "在手机上", "console": "在控制台"}[a.via]
	if a.ok {
		return Verdict{OK: true}
	}
	return Verdict{Why: "主人" + where + "点了不允许"}
}
