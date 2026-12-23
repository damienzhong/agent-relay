package app_test

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/team"
)

// productNeed makes, in the running background's data, a need whose
// developer delivered product version 1 with two screenshots and an MP4
// recording (IDE-visible team: nothing is dispatched, no AI runs).
func (b *backend) productNeed() (int64, team.Env) {
	b.t.Helper()
	ctx := context.Background()
	db := b.sys.DB
	handoff := filepath.Join(b.root, "handoff")
	if err := os.MkdirAll(handoff, 0o700); err != nil {
		b.t.Fatal(err)
	}
	ok := func(context.Context, *sql.Tx, string, team.Member) error { return nil }
	if _, err := team.Apply(ctx, db, team.Change{Action: "create", Name: "合成团队", ModuleName: "账本", Project: b.repo, Handoff: handoff}, ok); err != nil {
		b.t.Fatal(err)
	}
	// 这些用例从设计稿开始（方案关口关着），方案关口见 team/gates_test.go。
	_, _ = db.Exec("UPDATE ai_team SET gate_plan=0")
	for _, m := range []team.Member{
		{Name: "产品负责人", Role: "product", Tool: "kiro", Deliverable: "设计稿", Prompt: "整理需求"},
		{Name: "研发工程师", Role: "dev", Tool: "kiro", Deliverable: "实现", Prompt: "实现"},
		{Name: "独立验收", Role: "qa", Tool: "kiro", Deliverable: "验收报告", Prompt: "独立复核"},
	} {
		ts, _ := team.List(ctx, db)
		if _, err := team.Apply(ctx, db, team.Change{Action: "save", TeamID: ts[0].ID, ModuleID: ts[0].Modules[0].ID, Revision: ts[0].Revision, Member: m}, ok); err != nil {
			b.t.Fatal(err)
		}
	}
	ts, _ := team.List(ctx, db)
	tm := ts[0]
	if _, err := db.Exec("UPDATE ai_team SET ide_visible=1 WHERE id=?", tm.ID); err != nil {
		b.t.Fatal(err)
	}
	env, err := b.sys.Setup.TeamEnv(ctx, tm.ID)
	if err != nil {
		b.t.Fatal(err)
	}
	var product team.Member
	for _, a := range tm.Modules[0].Members {
		if a.Role == "product" {
			product = a
		}
	}
	n := 0
	rid := func() string { n++; return fmt.Sprintf("e2e-files-%04d", n) }
	id, _, err := team.CreateNeed(ctx, db, env, team.NeedIntake{TeamID: tm.ID, ModuleID: tm.Modules[0].ID, MemberID: product.ID, Goal: "在家庭账本里加一个邀请家人的入口。", Request: rid()})
	if err != nil {
		b.t.Fatal(err)
	}
	get := func() *team.Work {
		w, err := team.GetWork(ctx, db, tm.ID, id, handoff)
		if err != nil {
			b.t.Fatal(err)
		}
		return w
	}
	head := func(w *team.Work, who string) string {
		return "任务：" + w.Code + "\n步骤：S-" + strconv.FormatInt(w.Step.ID, 10) + "\n尝试：A-" + strconv.FormatInt(w.Step.Attempt.ID, 10) + "\n" + who + "：" + w.Step.Member.Name + "\n设计版本：第 1 版\n"
	}
	report := func(w *team.Work, text string) {
		if err := team.Act(ctx, db, env, tm.ID, team.Action{Task: id, Revision: w.Revision, Kind: "report", Request: rid(), Text: text}); err != nil {
			b.t.Fatal(err)
		}
	}
	w := get()
	ddir := filepath.Join(handoff, "agentrelay", w.Code, "design-v1")
	b.write(filepath.Join(ddir, "01-members.png"), "PNG design")
	report(w, head(w, "设计人")+"结论：设计完成\n需求名称：邀请家人一起记账\n\n## 方案要点\n- 邀请人决定家人能否记账\n\n## 研发验收要点\n- 成员页可以发起邀请\n\n## 设计稿\n| 编号 | 画面 | 文件 |\n|---|---|---|\n| 01 | 成员页 | 01-members.png |\n")
	w = get()
	if _, err := team.DecideDesign(ctx, db, env, tm.ID, team.Decide{Task: id, Step: w.Designs[0].Step, Kind: "approve", Request: rid(), Channel: "console"}); err != nil {
		b.t.Fatal(err)
	}
	w = get()
	if w.Snapshot == "" {
		b.t.Fatalf("no developer copy: %s %q", w.State, w.Reason)
	}
	b.write(filepath.Join(w.Snapshot, "invite.go"), "package app // v1\n")
	dir := filepath.Dir(w.Report)
	b.write(filepath.Join(dir, "01-members.png"), "PNG members v1")
	b.write(filepath.Join(dir, "02-invite.png"), "PNG invite v1")
	b.write(filepath.Join(dir, "03-flow.mp4"), "\x00\x00\x00\x18ftypmp42 synthetic")
	report(w, head(w, "研发人")+"结论：已完成\n\n## 改动摘要\n- 新增成员页的邀请入口\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 实测通过 | 合成 |\n\n"+
		"## 截图与录屏\n| 编号 | 画面 | 文件 | 来源 |\n|---|---|---|---|\n| 01 | 成员页 | 01-members.png | 真实运行 |\n| 02 | 邀请权限 | 02-invite.png | 模拟 |\n| 03 | 邀请流程录屏 | 03-flow.mp4 | 真实运行 |\n")
	if w = get(); w.State != "pending" || len(w.Products) != 1 {
		b.t.Fatalf("not delivered: %s %q", w.State, w.Reason)
	}
	return id, env
}

func (b *backend) filesSent() []string {
	var names []string
	for _, m := range b.messages() {
		if m.Kind == "file" && m.File != nil {
			names = append(names, m.File.Name+" "+m.File.Kind)
		}
	}
	return names
}

// cardWith is the first bot card or text (DingTalk-style notices are
// texts) with sub; its text is in Card.Body either way.
func (b *backend) cardWith(sub string) (devchat.Message, bool) {
	for _, m := range b.messages() {
		if m.Card == nil && m.Kind == "text" && m.From == "bot" {
			m.Card = &devchat.CardView{Body: m.Text}
		}
		if m.Card != nil && strings.Contains(m.Card.Title+"\n"+m.Card.Body, sub) {
			return m, true
		}
	}
	return devchat.Message{}, false
}

// P2.3.3 04A/04D over the stand-in channel, both styles: the files of a
// delivered product version go to the bound owner's private chat before
// its card; one that does not arrive gets its own card, and on Lark its
// 重新发送原件 sends only that file again, once, and only from the bound
// owner. DingTalk takes the screenshots, not the recording. No AI runs.
func TestE2EFiles(t *testing.T) {
	for _, style := range []im.ID{devchat.Lark, devchat.DingTalk} {
		t.Run(string(style)[:4], func(t *testing.T) {
			b := newBackend(t, style, "kiro")
			id, _ := b.productNeed()
			card, err := team.ProductCard(context.Background(), b.sys.DB, mustEnv(b, id), id)
			if err != nil {
				t.Fatal(err)
			}
			b.post("/api/fail", map[string]any{"channel": style, "files": 1}, nil) // the first upload does not arrive
			b.sys.PostProduct(context.Background(), card)
			var product devchat.Message
			b.eventually("the product card", func() bool { m, ok := b.cardWith("截图与录屏"); product = m; return ok })
			files := b.filesSent()
			body := product.Card.Body
			if style == devchat.Lark {
				if strings.Join(files, ",") != "02-invite.png image,03-flow.mp4 file" || !strings.Contains(body, "1 张截图、1 段录屏") || !strings.Contains(body, "成员页」没有送达") {
					t.Fatalf("files %v card:\n%s", files, body)
				}
			} else if strings.Join(files, ",") != "02-invite.png image" || !strings.Contains(body, "钉钉私聊收不了") || !strings.Contains(body, "成员页」没有送达") {
				t.Fatalf("files %v card:\n%s", files, body)
			}
			var resend devchat.Message
			b.eventually("the 附件没有送达 card", func() bool { m, ok := b.cardWith("截图没有送达"); resend = m; return ok })
			if !strings.Contains(resend.Card.Body, "不会重新调用 AI") {
				t.Fatalf("resend card %+v", resend.Card)
			}
			if style != devchat.Lark {
				// No buttons in this style: the card says to use the computer.
				if !strings.Contains(resend.Card.Body, "回到电脑") {
					t.Fatalf("dingtalk resend card %+v", resend.Card)
				}
				return
			}
			// Someone else in the chat taps it: dropped by the gate, nothing sent.
			var r struct {
				Result string `json:"result"`
			}
			b.post("/api/click", map[string]any{"channel": style, "message_id": resend.ID, "button": "重新发送原件", "sender": "ou_someone_else"}, &r)
			if r.Result == devchat.ResultAdmitted {
				t.Fatalf("a tap by someone else was admitted")
			}
			b.click(resend.ID, "重新发送原件")
			b.eventually("the resent screenshot", func() bool { return len(b.filesSent()) == 3 })
			if f := b.filesSent(); f[2] != "01-members.png image" {
				t.Fatalf("resent %v", f)
			}
			b.eventually("the resend answer", func() bool { _, ok := b.cardWith("已补发成品第 1 版的原件「01-members.png」"); return ok })
			b.click(resend.ID, "重新发送原件")
			b.eventually("the second answer", func() bool { _, ok := b.cardWith("已经发到手机了"); return ok })
			if f := b.filesSent(); len(f) != 3 {
				t.Fatalf("sent again: %v", f)
			}
			if n := b.n("SELECT COUNT(*) FROM team_run"); n != 0 {
				t.Fatalf("%d team runs", n)
			}
		})
	}
}

func mustEnv(b *backend, id int64) team.Env {
	b.t.Helper()
	tid, err := team.TeamOf(context.Background(), b.sys.DB, id)
	if err != nil {
		b.t.Fatal(err)
	}
	env, err := b.sys.Setup.TeamEnv(context.Background(), tid)
	if err != nil {
		b.t.Fatal(err)
	}
	return env
}
