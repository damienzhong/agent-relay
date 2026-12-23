package team

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"agentrelay/internal/redact"
)

// The files of a product version on the phone (P2.3.3 04A, 04D): with the
// product card the version's screenshots and recordings go to the owner's
// verified private chat, each its delivered original; one that does not
// arrive gets its own card with 重新发送原件, which sends only that file
// again. Nothing here calls an AI or uses model credits.

// Recipient is where a product version's files may go: the bound owner's
// verified private chat, checked by the caller just before the send (nil
// when it cannot be confirmed: then nothing is sent). Send sends one file
// (kind is its media type); Limit is the channel's limit for a media type.
type Recipient struct {
	Send   func(ctx context.Context, name string, data []byte, kind string) error
	Limit  func(kind string) int64
	Refuse func(name, kind string) string
}

// MaxShareFiles bounds the files of one version sent with its card (and
// numbers a file on its 补发 button).
const MaxShareFiles = 15

// ShareProduct sends the files of the latest product version of the card's
// task to rcpt before the card is posted, adds what became of them to the
// card and returns the cards to post in order: the product card, then one
// 附件未送达 card per file the channel did not take. why says why rcpt is
// nil. A version already shared (a restart) is not sent again.
func ShareProduct(ctx context.Context, db *sql.DB, env Env, c Card, rcpt *Recipient, why string) ([]Card, error) {
	w, err := load(ctx, db, c.Task)
	if err != nil {
		return []Card{c}, err
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil || len(products) == 0 {
		return []Card{c}, err
	}
	p := products[len(products)-1]
	if p.N != c.Version || p.Digest == "" || p.Verdict != "已完成" {
		return []Card{c}, nil
	}
	var files []int // indexes into p.Media, 0-based
	var unfit []string
	for i, m := range p.Media {
		switch {
		case m.Problem != "" && !(m.Kind == "video" && p.NoVideo != ""):
			unfit = append(unfit, mediaProblem(m)+"，没有发送。")
		case m.Problem == "" && len(files) < MaxShareFiles:
			files = append(files, i)
		}
	}
	if len(files) == 0 && len(unfit) == 0 {
		return []Card{c}, nil
	}
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里看"
	if rcpt == nil {
		c.Add("**截图与录屏**：" + why + "，没有发到手机。" + where + "。")
		return []Card{c}, nil
	}
	// The delivery says something like a credential: no file leaves the
	// Mac either (a picture cannot be screened).
	if rel, err := filepath.Rel(env.Handoff, p.Path); err != nil || sensitiveReport(env.Handoff, rel) {
		c.Add("**截图与录屏**：交付说明里有像密钥的敏感内容，或读不到交付说明，为了安全没有发到手机。" + where + "。")
		return []Card{c}, nil
	}
	send := func(name string, data []byte, kind string) error { return rcpt.Send(ctx, name, data, kind) }
	var pics, videos, skipped int
	var failed []int
	var local, unsure []string
	reasons := map[int]string{}
	for _, i := range files {
		m := p.Media[i]
		r, err := SendProductFile(ctx, db, env, Resend{Task: w.ID, Version: p.N, Path: m.File, Request: shareRequest(w.ID, p.N, i), Send: send, Limit: rcpt.Limit, Refuse: rcpt.Refuse, Initial: true})
		if err != nil {
			return []Card{c}, err
		}
		switch r.State {
		case FileSent:
			if m.Kind == "video" {
				videos++
			} else {
				pics++
			}
		case FileFailed:
			failed = append(failed, i)
			reasons[i] = r.Reason
		case FileLocal:
			local = append(local, r.Text)
		case FileSkip:
			if r.Reason == "sending" && staleSending(ctx, db, env, w.ID, p.N, m.File) {
				// Stuck in sending for more than staleSend (AgentRelay
				// stopped mid-upload): not claimed to have arrived; its
				// own card offers 重新发送原件, which checks again first.
				failed = append(failed, i)
				reasons[i] = "上次发送中途中断，超过 5 分钟没有确认送达"
			} else if r.Reason == "sending" {
				// A send of an earlier start that got no answer: not
				// claimed to have arrived, and not sent twice.
				unsure = append(unsure, r.Text)
			} else {
				skipped++
			}
		default:
			skipped++
		}
	}
	var parts []string
	if pics > 0 {
		parts = append(parts, fmt.Sprintf("%d 张截图", pics))
	}
	if videos > 0 {
		parts = append(parts, fmt.Sprintf("%d 段录屏", videos))
	}
	line := "**截图与录屏**："
	if len(parts) > 0 {
		line += "已把 " + strings.Join(parts, "、") + "发到这个私聊（成品第 " + strconv.Itoa(p.N) + " 版交付的原件）。"
	} else if skipped > 0 && len(failed) == 0 {
		if len(unsure) > 0 {
			line += "其余原件之前已经发到这个私聊了。"
		} else {
			line += "这一版的原件之前已经发到这个私聊了。"
		}
	}
	for _, i := range failed {
		line += "「" + p.Media[i].N + " " + p.Media[i].Name + "」没有送达，下面可以单独补发。"
	}
	for _, t := range unsure {
		line += t
	}
	for _, t := range local {
		line += t
	}
	for _, t := range unfit {
		line += t
	}
	c.Add(line)
	out := []Card{c}
	for _, i := range failed {
		rc, err := ResendCard(ctx, db, env, w.ID, p.N, i+1, reasons[i])
		if err != nil {
			return out, err
		}
		out = append(out, rc)
	}
	return out, nil
}

// shareRequest identifies the push of one file with the card (requestRE).
func shareRequest(task int64, n, i int) string {
	return fmt.Sprintf("share-%d-%d-%d", task, n, i+1)
}

func sensitiveReport(handoff, rel string) bool {
	_, b, _, err := ReadFile(handoff, rel)
	if err != nil {
		return true
	}
	return redact.Screen(string(b)) != string(b)
}

// ResendCard is the card of one file of product version n that did not
// arrive (04D): which file, that the original is still on the Mac, and
// that 重新发送原件 sends only it again, without an AI. file is the
// file's place in the version's media, from 1.
func ResendCard(ctx context.Context, db *sql.DB, env Env, id int64, n, file int, reason string) (Card, error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return Card{}, err
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return Card{}, err
	}
	var p *Product
	for i := range products {
		if products[i].N == n {
			p = &products[i]
		}
	}
	if p == nil || file < 1 || file > len(p.Media) {
		return Card{}, fmt.Errorf("team: no file %d of version %d of %s", file, n, Code(id))
	}
	m := p.Media[file-1]
	what := "截图"
	if m.Kind == "video" {
		what = "录屏"
	}
	c := Card{Task: id, Kind: "resend", Version: n, File: file, Title: project + " / " + Code(id) + " · " + w.Title}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s没有送达** · 成品第 %d 版\n", what, n)
	fmt.Fprintf(&b, "「%s %s」（%s）没有发到这个私聊", m.N, m.Name, sourceWord(m.Source))
	if reason != "" {
		fmt.Fprintf(&b, "：%s", clipRunes(reason, 80))
	}
	b.WriteString("。其他附件不受影响。\n")
	fmt.Fprintf(&b, "原件还在这台 Mac 上 · 第 %d 版 · SHA-256 %s\n", n, short(m.SHA))
	b.WriteString("只补发这一个原件，发之前重新核对收件人、版本和文件摘要；不会重新调用 AI，也不耗模型额度。")
	body := b.String()
	if redact.Screen(body) != body {
		body = fmt.Sprintf("**附件没有送达** · 成品第 %d 版\n回到电脑在「AI 团队 → 协作任务 → %s」里看。", n, Code(id))
	}
	c.Body = body
	c.Plain = body + "\n这个渠道用不了按钮：回到电脑在「AI 团队 → 协作任务 → " + Code(id) + "」里看。"
	return c, nil
}

// The option of 重新发送原件: the version and the file's place (resend-v2-3).
var resendOptionRE = regexp.MustCompile(`^resend-v([1-9][0-9]{0,2})-([1-9][0-9]?)$`)

// PhoneResend is 重新发送原件 on a 附件未送达 card.
const PhoneResend = "resend"

// ResendOption is the option of 重新发送原件 for file (from 1) of version n.
func ResendOption(n, file int) string { return fmt.Sprintf("resend-v%d-%d", n, file) }

// ParseResendOption reads a 重新发送原件 option.
func ParseResendOption(o string) (n, file int, ok bool) {
	m := resendOptionRE.FindStringSubmatch(o)
	if m == nil {
		return 0, 0, false
	}
	n, _ = strconv.Atoi(m[1])
	file, _ = strconv.Atoi(m[2])
	return n, file, true
}

// productResend answers 重新发送原件: that version's original file again,
// to the recipient the caller confirmed for this tap (env.Phone).
func productResend(ctx context.Context, db *sql.DB, env Env, w *Work, title string, n, file int, request string) (string, string, error) {
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里看"
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return "", "", err
	}
	var p *Product
	for i := range products {
		if products[i].N == n {
			p = &products[i]
		}
	}
	if p == nil || file > len(p.Media) {
		return title, "找不到这个附件，没有发送。" + where + "。", nil
	}
	if env.Phone == nil {
		why := env.PhoneWhy
		if why == "" {
			why = "确认不了收件人"
		}
		return title, "没有补发：" + why + "。" + where + "。", nil
	}
	// The delivery is read again: one that now says something like a
	// credential sends nothing.
	if rel, err := filepath.Rel(env.Handoff, p.Path); err != nil || sensitiveReport(env.Handoff, rel) {
		return title, "没有补发：这一版的交付说明里有像密钥的敏感内容，或读不到交付说明。" + where + "。", nil
	}
	m := p.Media[file-1]
	send := func(name string, data []byte, kind string) error { return env.Phone.Send(ctx, name, data, kind) }
	r, err := SendProductFile(ctx, db, env, Resend{Task: w.ID, Version: n, Path: m.File, Request: "phone-" + digest([]byte(request))[:40], Send: send, Limit: env.Phone.Limit, Refuse: env.Phone.Refuse})
	if err != nil {
		return "", "", err
	}
	text := r.Text
	if latest := products[len(products)-1].N; n < latest {
		text += fmt.Sprintf("\n这是第 %d 版的原件，研发已经交了第 %d 版。", n, latest)
	}
	return title, text, nil
}

// staleSending reports whether file of product version n of task has
// been in sending for more than staleSend.
func staleSending(ctx context.Context, db *sql.DB, env Env, task int64, n int, file string) bool {
	var at int64
	err := db.QueryRowContext(ctx, `SELECT r.at FROM team_resend r JOIN team_step s ON s.id=r.step_id WHERE r.task_id=? AND s.kind='develop' AND s.round=? AND r.path=? AND r.state='sending'`,
		task, n, filepath.Clean(file)).Scan(&at)
	return err == nil && env.now()-at > staleSend.Milliseconds()
}
