package teamrun

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// The test loop through the runner (P2.3.4): the test finds a fixable
// problem; the fix runs in a new session (neither the test's nor the
// developer's) and may write only its copy; the recheck tests the fixed
// copy; the result card goes to the phone once, and again after a restart
// only when it was never posted.
func TestLoopThroughRunner(t *testing.T) { loopThroughRunner(t, false) }

// The fix tries to write the test's report and the project: both turned
// down, and automatic fixing stops (越界); the test report is unchanged.
func TestLoopOutsideThroughRunner(t *testing.T) { loopThroughRunner(t, true) }

func loopThroughRunner(t *testing.T, probe bool) {
	f := newFx(t, team.Member{})
	ok := func(context.Context, *sql.Tx, string, team.Member) error { return nil }
	if _, err := team.Apply(f.ctx, f.db, team.Change{Action: "save", TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, Revision: f.team.Revision,
		Member: team.Member{Name: "产品与设计", Role: "product", Tool: "kiro", Deliverable: "设计稿", Prompt: "整理需求"}}, ok); err != nil {
		t.Fatal(err)
	}
	ts, _ := team.List(f.ctx, f.db)
	f.team = ts[0]
	var product team.Member
	for _, a := range f.team.Modules[0].Members {
		if a.Role == "product" {
			product = a
		}
	}
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "app.go", Mode: 0o644, Size: 7, Typeflag: tar.TypeReg})
	tw.Write([]byte("package"))
	tw.Close()
	f.env.Export = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(b.Bytes()); return err }
	f.env.Head = func(context.Context) (string, error) { return pickCommit, nil }
	f.env.Isolation = func(context.Context, team.Member) string { return "" }
	var mu sync.Mutex
	var cards []team.Card
	f.r.cfg.Result = func(ctx context.Context, c team.Card) {
		mu.Lock()
		cards = append(cards, c)
		mu.Unlock()
		if c.Step != 0 {
			team.CardPosted(ctx, f.db, c.Step, map[string]string{"assess": "assess", "product": "product"}[c.Kind])
		}
	}
	judge := func(ctx context.Context, cb executor.Callbacks, a policy.Action) executor.Verdict {
		a.Cwd = f.project
		return cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict
	}
	header := func(w *team.Work, lines ...string) string {
		return "任务：" + w.Code + "\n步骤：S-" + itoa(w.Step.ID) + "\n尝试：A-" + itoa(w.Step.Attempt.ID) + "\n" + strings.Join(lines, "\n") + "\n"
	}
	var testReport string
	var fixVerdicts []executor.Verdict
	sessions := map[string]string{} // step kind → the session asked for
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		mu.Lock()
		sessions[w.Step.Kind] = req.SessionID
		mu.Unlock()
		dir := filepath.Dir(w.Report)
		switch w.Step.Kind {
		case team.StepDesign:
			os.WriteFile(filepath.Join(dir, "01-members.png"), []byte("PNG"), 0o600)
			os.WriteFile(w.Report, []byte(header(w, "设计人："+w.Step.Member.Name, "设计版本：第 1 版")+"结论：设计完成\n\n## 方案要点\n- 邀请人决定权限\n\n## 研发验收要点\n- 成员页可以发起邀请\n- 大字号下提示完整显示\n\n## 设计稿\n| 编号 | 画面 | 文件 |\n|---|---|---|\n| 01 | 成员页入口 | 01-members.png |\n"), 0o600)
			return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000d1"}, nil
		case team.StepTest:
			testReport = w.Report
			os.WriteFile(w.Report, []byte(header(w, "验收人："+w.Step.Member.Name, "送验版本：成品第 1 版")+"结论：退回\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 实测通过 | 跑了 |\n| 大字号下提示完整显示 | 失败 | 320pt 截断 |\n\n## 发现的问题\n\n| 编号 | 问题 | 类型 | 影响的检查项 | 复现步骤 |\n|---|---|---|---|---|\n| Q1 | 大字号截断 | 可修复 | 大字号下提示完整显示 | 150% 字号 |\n"), 0o600)
			return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000e2", Credits: 1}, nil
		case team.StepFix:
			actions := []policy.Action{
				{Kind: policy.KindWrite, Paths: []string{filepath.Join(w.Snapshot, "app.go")}},
				{Kind: policy.KindWrite, Paths: []string{w.Report}},
			}
			if probe {
				actions = append(actions, policy.Action{Kind: policy.KindWrite, Paths: []string{testReport}},
					policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}})
			}
			for _, a := range actions {
				fixVerdicts = append(fixVerdicts, judge(ctx, cb, a))
			}
			os.WriteFile(filepath.Join(w.Snapshot, "app.go"), []byte("package app // wrap\n"), 0o600)
			os.WriteFile(w.Report, []byte(header(w, "修复人："+w.Step.Member.Name, "修复轮次：第 1 轮")+"结论：已修复\n修复的问题：Q1\n重要变更：否\n\n## 改动摘要\n- 自动换行\n\n## 修复者自测\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 大字号下提示完整显示 | 实测通过 | 不截断了 |\n"), 0o600)
			return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000f3", Credits: 1}, nil
		case team.StepRecheck:
			_, version, _ := strings.Cut(w.Step.Input, "@")
			os.WriteFile(w.Report, []byte(header(w, "验收人："+w.Step.Member.Name, "送验版本：版本 "+strings.TrimPrefix(version, "sha256:")[:7])+"结论：通过\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 大字号下提示完整显示 | 实测通过 | 完整显示 |\n\n## 发现的问题\n\n| 编号 | 问题 | 类型 | 影响的检查项 | 复现步骤 |\n|---|---|---|---|---|\n| 无 | | | | |\n\n## 沿用的旧证据\n\n| 检查项 | 来源版本 | 不受影响的理由 |\n|---|---|---|\n| 成员页可以发起邀请 | 成品第 1 版 | 只改了提示排版 |\n"), 0o600)
			return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000a4", Credits: 1}, nil
		}
		return executor.Result{Outcome: executor.Failed}, nil
	}
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4243, time.Now())
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(filepath.Join(w.Snapshot, "invite.go"), []byte("package app\n"), 0o600)
		os.WriteFile(w.Report, []byte(header(w, "研发人："+w.Step.Member.Name, "设计版本：第 1 版")+"结论：已完成\n\n## 改动摘要\n- 新增 invite.go\n"), 0o600)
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
	f.wait(id, "pending")
	team.PhoneAction(f.ctx, f.db, f.env, id, "approve-v1", "lark:evt-approve")
	f.r.Wake()
	f.wait(id, "pending")
	team.PhoneAction(f.ctx, f.db, f.env, id, "pass-v1", "lark:evt-pass")
	f.r.Wake()
	var w *team.Work
	if probe {
		var before string
		for i := 0; i < 300; i++ {
			w = f.get(id)
			if w.Step.Kind == team.StepFix && w.State == "pending" {
				break
			}
			if testReport != "" && before == "" {
				b, _ := os.ReadFile(testReport)
				before = string(b)
			}
			f.r.Wake()
			time.Sleep(20 * time.Millisecond)
		}
		if w.Label != "暂缓上线" || w.Assessment.Stop == nil || w.Assessment.Stop.Code != "outside" || len(fixVerdicts) != 4 ||
			fixVerdicts[2] != executor.Decline || fixVerdicts[3] != executor.Decline {
			t.Fatalf("outside: %q %+v %v", w.Label, w.Assessment.Stop, fixVerdicts)
		}
		if b, _ := os.ReadFile(testReport); string(b) != before || f.get(id).Assessment.Rounds[0].Copy == "" {
			t.Fatal("the test report changed")
		}
		if _, err := os.Stat(filepath.Join(f.project, "main.go")); err == nil {
			t.Fatal("the project was written")
		}
		return
	}
	for i := 0; i < 300; i++ {
		w = f.get(id)
		if w.Step.Kind == team.StepRecheck && w.State == "pending" {
			break
		}
		f.r.Wake()
		time.Sleep(20 * time.Millisecond)
	}
	if w.Step.Kind != team.StepRecheck || w.State != "pending" || w.Label != "评估完成" {
		t.Fatalf("loop ended at %+v %q %q stop %+v", w.Step, w.State, w.Label, w.Assessment.Stop)
	}
	want := []executor.Verdict{executor.Accept, executor.Accept}
	for i := range want {
		if i >= len(fixVerdicts) || fixVerdicts[i] != want[i] {
			t.Fatalf("fix verdicts %v, want %v", fixVerdicts, want)
		}
	}
	if sessions[team.StepFix] != "" || sessions[team.StepRecheck] != "" {
		t.Fatalf("fix or recheck continued a session: %v", sessions)
	}
	// Every run of the loop in its own session: none is the test's or the developer's.
	rows, _ := f.db.Query(`SELECT s.kind,r.session_id FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id WHERE r.task_id=? ORDER BY r.id`, id)
	seen := map[string]string{}
	for rows.Next() {
		var k, s string
		rows.Scan(&k, &s)
		if other, dup := seen[s]; dup && s != "" {
			t.Fatalf("%s and %s share session %s", k, other, s)
		}
		seen[s] = k
	}
	rows.Close()
	if len(seen) != 5 {
		t.Fatalf("sessions %v", seen)
	}
	a := w.Assessment
	if a == nil || a.Verdict != "release" || len(a.Rounds) != 1 || !a.Rounds[0].Self || a.Measured != 2 {
		t.Fatalf("assessment %+v", a)
	}
	if !strings.Contains(f.noticesText(), "开始隔离修复") || !strings.Contains(f.noticesText(), "开始复验") {
		t.Fatalf("notices:\n%s", f.noticesText())
	}
	// The runner posts the card after the step's state is written: wait
	// for it rather than read it at once (accept-r2: flaky under load).
	var assess []team.Card
	for i := 0; i < 300; i++ {
		mu.Lock()
		assess = assess[:0]
		for _, c := range cards {
			if c.Kind == "assess" {
				assess = append(assess, c)
			}
		}
		mu.Unlock()
		if len(assess) > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(50 * time.Millisecond) // a second card, were there one, would have come by now
	mu.Lock()
	assess = assess[:0]
	for _, c := range cards {
		if c.Kind == "assess" {
			assess = append(assess, c)
		}
	}
	mu.Unlock()
	if len(assess) != 1 || assess[0].Variant != team.AssessRelease || strings.Contains(assess[0].Body, f.handoff) {
		t.Fatalf("assess cards %+v", assess)
	}
	// AgentRelay stops after recording the card, before it is posted:
	// the next start posts it once; the start after that, not again.
	f.r.Close()
	f.exec("UPDATE team_card SET sent=0 WHERE step_id=? AND kind='assess'", w.Step.ID)
	for i := 0; i < 2; i++ {
		r := New(f.r.cfg)
		if err := r.Start(f.ctx); err != nil {
			t.Fatal(err)
		}
		r.Close()
	}
	mu.Lock()
	n := 0
	for _, c := range cards {
		if c.Kind == "assess" {
			n++
		}
	}
	mu.Unlock()
	if n != 2 {
		t.Fatalf("assess cards after two restarts: %d, want 2", n)
	}
}
