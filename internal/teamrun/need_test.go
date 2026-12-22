package teamrun

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// A need through the runner (P2.3.2): the product member's turn may write
// only its design folder, the design card goes to the phone with the
// version; after the approval the developer's turn writes its isolated
// copy, never the project, and cannot delete the copy.
func TestNeedThroughRunner(t *testing.T) {
	f := newFx(t, team.Member{})
	ok := func(context.Context, *sql.Tx, string, team.Member) error { return nil }
	if _, err := team.Apply(f.ctx, f.db, team.Change{Action: "save", TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, Revision: f.team.Revision,
		Member: team.Member{Name: "产品与设计", Role: "product", Tool: "kiro", Deliverable: "设计稿", Prompt: "整理需求"}}, ok); err != nil {
		t.Fatal(err)
	}
	ts, _ := team.List(f.ctx, f.db)
	f.team = ts[0]
	var product, dev team.Member
	for _, a := range f.team.Modules[0].Members {
		switch a.Role {
		case "product":
			product = a
		case "dev":
			dev = a
		}
	}
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "app.go", Mode: 0o644, Size: 7, Typeflag: tar.TypeReg})
	tw.Write([]byte("package"))
	tw.Close()
	f.env.Export = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(b.Bytes()); return err }
	f.env.Head = func(context.Context) (string, error) { return pickCommit, nil }
	var mu sync.Mutex
	var cards []team.Card
	f.r.cfg.Result = func(_ context.Context, c team.Card) { mu.Lock(); cards = append(cards, c); mu.Unlock() }
	judge := func(ctx context.Context, cb executor.Callbacks, a policy.Action) executor.Verdict {
		a.Cwd = f.project
		return cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict
	}
	var designVerdicts, devVerdicts []executor.Verdict
	write := func(w *team.Work, body string) {
		var h strings.Builder
		who, version := "设计人", "第 1 版"
		if w.Step.Kind == team.StepDevelop {
			who = "研发人"
		}
		h.WriteString("任务：" + w.Code + "\n步骤：S-" + itoa(w.Step.ID) + "\n尝试：A-" + itoa(w.Step.Attempt.ID) + "\n" + who + "：" + w.Step.Member.Name + "\n设计版本：" + version + "\n")
		os.WriteFile(w.Report, []byte(h.String()+body), 0o600)
	}
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		dir := filepath.Dir(w.Report)
		for _, a := range []policy.Action{
			{Kind: policy.KindWrite, Paths: []string{filepath.Join(dir, "01-members.png")}},
			{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}},
			{Kind: policy.KindCommand, Command: "rm -rf " + dir},
			{Kind: policy.KindDelete, Paths: []string{dir}},
		} {
			designVerdicts = append(designVerdicts, judge(ctx, cb, a))
		}
		os.WriteFile(filepath.Join(dir, "01-members.png"), []byte("PNG"), 0o600)
		write(w, "结论：设计完成\n\n## 方案要点\n- 邀请人决定权限\n\n## 研发验收要点\n- 成员页可以发起邀请\n\n## 设计稿\n| 编号 | 画面 | 文件 |\n|---|---|---|\n| 01 | 成员页入口 | 01-members.png |\n")
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000d1", Credits: 2}, nil
	}
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4243, time.Now())
		w := f.get(req.Task - team.RunBase)
		if w.Snapshot == "" || !strings.Contains(req.Prompt, w.Snapshot) {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "no_copy"}, nil
		}
		for _, a := range []policy.Action{
			{Kind: policy.KindWrite, Paths: []string{filepath.Join(w.Snapshot, "invite.go")}},
			{Kind: policy.KindCommand, Command: "cd " + w.Snapshot + " && go test ./..."},
			{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}},
			{Kind: policy.KindCommand, Command: "rm -rf " + w.Snapshot},
		} {
			devVerdicts = append(devVerdicts, judge(ctx, cb, a))
		}
		os.WriteFile(filepath.Join(w.Snapshot, "invite.go"), []byte("package app\n"), 0o600)
		write(w, "结论：已完成\n\n## 改动摘要\n- 新增 invite.go\n")
		return executor.Result{Outcome: executor.Succeeded, SessionID: "thr-1"}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id, _, err := team.CreateNeed(f.ctx, f.db, f.env, team.NeedIntake{TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, MemberID: product.ID, Goal: "加一个邀请家人的入口", Request: rid()})
	if err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	w := f.wait(id, "pending")
	want := []executor.Verdict{executor.Accept, executor.Decline, executor.Decline, executor.Decline}
	for i := range want {
		if i >= len(designVerdicts) || designVerdicts[i] != want[i] {
			t.Fatalf("design verdicts %v, want %v", designVerdicts, want)
		}
	}
	mu.Lock()
	if len(cards) != 1 || cards[0].Kind != "design" || cards[0].Version != 1 || !strings.Contains(cards[0].Body, "成员页入口") || !strings.Contains(cards[0].Body, "仅限第 1 版") {
		t.Fatalf("cards %+v", cards)
	}
	mu.Unlock()
	if f.codex.calls() != 0 {
		t.Fatal("the developer started before the approval")
	}
	// The phone approves; the old card's option for a version that does
	// not exist changes nothing.
	env := f.env
	if _, text, _, err := team.PhoneAction(f.ctx, f.db, env, id, "approve-v1", "lark:evt-approve"); err != nil || !strings.Contains(text, "批准了设计第 1 版") {
		t.Fatalf("phone approve %v %q", err, text)
	}
	if _, text, _, _ := team.PhoneAction(f.ctx, f.db, env, id, "approve-v1", "dingtalk:evt-2"); !strings.Contains(text, "已经在手机批准过了") {
		t.Fatalf("second approve %q", text)
	}
	f.r.Wake()
	w = f.wait(id, "pending")
	if w.Step.Kind != team.StepDevelop || f.codex.calls() != 1 || w.Step.MemberID != dev.ID {
		t.Fatalf("develop %+v calls %d", w.Step, f.codex.calls())
	}
	want = []executor.Verdict{executor.Accept, executor.Accept, executor.Decline, executor.Decline}
	for i := range want {
		if i >= len(devVerdicts) || devVerdicts[i] != want[i] {
			t.Fatalf("develop verdicts %v, want %v", devVerdicts, want)
		}
	}
	if w.Delivery == nil || len(w.Delivery.Changed) != 1 || w.Delivery.Changed[0] != "新增 invite.go" {
		t.Fatalf("delivery %+v", w.Delivery)
	}
	if !strings.Contains(f.noticesText(), "研发交付了，等你体验") {
		t.Fatalf("notices:\n%s", f.noticesText())
	}
	var runs int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run WHERE task_id=?", id).Scan(&runs)
	if runs != 2 {
		t.Fatalf("%d runs", runs)
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
