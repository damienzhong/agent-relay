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
	// The accepted commit (P3): the base with the fixed copy's changes.
	var rb bytes.Buffer
	rw := tar.NewWriter(&rb)
	for _, fl := range [][2]string{{"app.go", "package app // wrap\n"}, {"invite.go", "package app\n"}} {
		rw.WriteHeader(&tar.Header{Name: fl[0], Mode: 0o644, Size: int64(len(fl[1])), Typeflag: tar.TypeReg})
		rw.Write([]byte(fl[1]))
	}
	rw.Close()
	f.env.Export = func(_ context.Context, commit string, w io.Writer) error {
		if commit == relCommit {
			_, err := w.Write(rb.Bytes())
			return err
		}
		_, err := w.Write(b.Bytes())
		return err
	}
	f.env.Head = func(context.Context) (string, error) { return pickCommit, nil }
	f.env.Isolation = func(context.Context, team.Member) string { return "" }
	var mu sync.Mutex
	var cards []team.Card
	lost := map[string]int{} // release card kind → posts that do not go out
	f.r.cfg.Result = func(ctx context.Context, c team.Card) {
		mu.Lock()
		cards = append(cards, c)
		mu.Unlock()
		if c.Step != 0 {
			team.CardPosted(ctx, f.db, c.Step, map[string]string{"assess": "assess", "product": "product"}[c.Kind])
		}
		if c.Kind == "release" && c.Code != "" {
			mu.Lock()
			fail := lost[c.Code] > 0
			if fail {
				lost[c.Code]--
			}
			mu.Unlock()
			if !fail {
				team.ReleaseCardPosted(ctx, f.db, c.Release, c.Code)
			}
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
		if req.Task >= team.CheckBase {
			// A retro or a regular check the finished need starts on its own
			// (its timing varies): not a step of this test.
			return executor.Result{Outcome: executor.Succeeded, Reply: "没有要补的。"}, nil
		}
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
	releaseThroughRunner(t, f, id, &mu, &cards, lost)
}

const relCommit = "c0ffee11c0ffee0000000000000000000000ab12"

// fakeRelease is a release program for the runner's test (never shipped):
// a shell script keeping the platform's state (0 before the merge, 1
// merged, 2 deployed) next to it and logging every call.
const fakeRelease = `#!/bin/sh
s=$(cat "$0.state" 2>/dev/null || echo 0)
cat >/dev/null
echo "$1" >>"$0.log"
old='{"id":"v1.7.2","version":"v1.7.2","commit":"36da8be0000000000000000000000000000000aa"}'
new='{"id":"B-180","version":"v1.8.0","digest":"sha256:180","commit":"` + relCommit + `"}'
head=` + pickCommit + `
live=$old
[ "$s" -ge 1 ] && head=` + relCommit + `
[ "$s" -ge 2 ] && live=$new
case "$1" in
plan) printf '{"ok":true,"state":"done","main_head":"%s","live":%s,"build":%s,"previous":%s,"compatible":true,"impact":"全部用户","verify":"上线后验证版本和入口","recover":"可恢复上一个应用版本"}' "$head" "$live" "$new" "$old" ;;
merge) echo 1 >"$0.state"; printf '{"ok":true,"state":"done","main_head":"` + relCommit + `","live":%s,"effective":true}' "$live" ;;
deploy) echo 2 >"$0.state"; printf '{"ok":true,"state":"done","main_head":"%s","live":%s,"effective":true}' "$head" "$new" ;;
verify) printf '{"ok":true,"state":"done","main_head":"%s","live":%s,"effective":true,"checks":[{"name":"线上版本","actual":"v1.8.0 已生效","pass":true}],"window":"12:56–13:01"}' "$head" "$live" ;;
*) exit 2 ;;
esac
`

// releaseThroughRunner: after 建议上线, the owner plans and approves a
// release; the runner runs merge → deploy → verify once each (no model is
// called) and posts the notice and the live card. A card that did not go
// out is posted again after a restart, and only the card: no step is run
// again.
func releaseThroughRunner(t *testing.T, f *fx, id int64, mu *sync.Mutex, cards *[]team.Card, lost map[string]int) {
	// The program's folder without links: the default TMPDIR on macOS
	// (/var/folders) goes through /private, and a path with a link in it
	// is refused.
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(dir, "release-tool")
	if err := os.WriteFile(prog, []byte(fakeRelease), 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := team.SetReleaseConfig(f.ctx, f.db, f.env, f.team.ID, prog, []team.ReleaseEnv{{Name: "生产环境", Production: true}}); err != nil {
		t.Fatal(err)
	}
	calls := func(action string) int {
		b, _ := os.ReadFile(prog + ".log")
		return strings.Count(string(b), action+"\n")
	}
	released := func(kind string) int {
		mu.Lock()
		defer mu.Unlock()
		n := 0
		for _, c := range *cards {
			if c.Kind == "release" && c.Code == kind {
				n++
			}
		}
		return n
	}
	var runs int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run WHERE task_id=?", id).Scan(&runs)
	r := New(f.r.cfg)
	if err := r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	lost["notice"] = 1 // the first notice does not go out
	mu.Unlock()
	p, err := team.PlanRelease(f.ctx, f.db, f.env, f.team.ID, team.PlanIn{Task: id, Commit: relCommit, Env: "生产环境", Request: rid()})
	if err != nil || p.Release == nil {
		t.Fatalf("plan %+v %v", p, err)
	}
	rel := p.Release
	r.Wake()
	for i := 0; i < 300 && released("notice") == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	r.Close()
	if released("notice") != 1 || calls("merge")+calls("deploy") != 0 {
		t.Fatalf("notice %d, writes before approval %d", released("notice"), calls("merge")+calls("deploy"))
	}
	// Restart: the notice that did not go out, once more.
	r = New(f.r.cfg)
	if err := r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300 && released("notice") < 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if released("notice") != 2 || calls("merge")+calls("deploy") != 0 {
		t.Fatalf("notice after restart %d", released("notice"))
	}
	d, err := team.ApproveRelease(f.ctx, f.db, f.env, f.team.ID, team.Approve{Release: rel.ID, Digest: rel.Digest, Request: rid(), Owner: true, Channel: "console"})
	if err != nil || !d.Done {
		t.Fatalf("approve %+v %v", d, err)
	}
	mu.Lock()
	lost["live"] = 1
	mu.Unlock()
	r.Wake()
	var got *team.Release
	for i := 0; i < 300; i++ {
		got, _ = team.ReleaseByID(f.ctx, f.db, rel.ID)
		if got.State == "live" && released("live") > 0 {
			break
		}
		r.Wake()
		time.Sleep(20 * time.Millisecond)
	}
	r.Close()
	if got.State != "live" || calls("merge") != 1 || calls("deploy") != 1 || calls("verify") != 1 {
		t.Fatalf("release %s: merge %d deploy %d verify %d (%s)", got.State, calls("merge"), calls("deploy"), calls("verify"), got.Reason)
	}
	r = New(f.r.cfg)
	if err := r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 300 && released("live") < 2; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	r.Close()
	if released("live") != 2 || calls("merge") != 1 || calls("deploy") != 1 || calls("verify") != 1 {
		t.Fatalf("after restart: live cards %d, merge %d deploy %d verify %d", released("live"), calls("merge"), calls("deploy"), calls("verify"))
	}
	var after int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run WHERE task_id=?", id).Scan(&after)
	if after != runs {
		t.Fatalf("the release called a model: runs %d → %d", runs, after)
	}
	if w := f.get(id); w.Label != "已上线" {
		t.Fatalf("list label %q", w.Label)
	}
}
