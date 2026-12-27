package teamrun

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/policy"
	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

const synthCommit = "18bd8a0c0ffee0000000000000000000000000aa"

// fakeExec is a member's tool: each Run calls do, which decides what the
// "CLI" does; the requests are kept.
type fakeExec struct {
	id executor.ID
	mu sync.Mutex
	do func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error)
	rq []executor.Request
}

func (f *fakeExec) ID() executor.ID { return f.id }
func (f *fakeExec) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	f.mu.Lock()
	f.rq = append(f.rq, req)
	n := len(f.rq)
	do := f.do
	f.mu.Unlock()
	return do(ctx, n, req, cb)
}
func (f *fakeExec) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.rq)
}
func (f *fakeExec) req(i int) executor.Request {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.rq[i]
}

type fx struct {
	t       *testing.T
	ctx     context.Context
	db      *sql.DB
	root    string
	home    string
	project string
	handoff string
	env     team.Env
	team    team.Team
	qa      team.Member
	kiro    *fakeExec
	codex   *fakeExec
	r       *Runner
	mu      sync.Mutex
	notices []string
	n       int
	// folder is where the bound Kiro session was opened ("": the project).
	folder string
}

func real(t *testing.T, p string) string {
	t.Helper()
	if err := os.MkdirAll(p, 0o700); err != nil {
		t.Fatal(err)
	}
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func newFx(t *testing.T, qa team.Member) *fx {
	t.Helper()
	return newFxAt(t, qa, nil)
}

// newFxAt is newFx with the handoff folder at handoff(root) (root is the
// fixture's folder; the runner's $TMPDIR is root/tmp); nil is the usual
// ~/workspace/.kiro-out/demo-handoff.
func newFxAt(t *testing.T, qa team.Member, handoff func(root string) string) *fx {
	t.Helper()
	root := real(t, t.TempDir())
	f := &fx{t: t, ctx: context.Background(), root: root}
	f.home = real(t, filepath.Join(root, "home"))
	f.project = real(t, filepath.Join(f.home, "workspace", "demo-app"))
	if handoff == nil {
		f.handoff = real(t, filepath.Join(f.home, "workspace", ".kiro-out", "demo-handoff"))
	} else {
		f.handoff = real(t, handoff(root))
	}
	data := real(t, filepath.Join(root, "data"))
	db, err := store.Open(filepath.Join(root, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f.db = db
	for _, tool := range []string{"kiro", "codex"} {
		f.exec(`INSERT INTO executor_profile (executor, cli_path, cli_version, home_dir, login_state, updated_at) VALUES (?, '/synthetic/cli', '3.8.2', '/synthetic/home', 'passed', 0)`, tool)
		res, err := db.Exec(`INSERT INTO workspace (executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (?, 'demo-app', '', 'plain', 'plain', '', 0)`, tool)
		if err != nil {
			t.Fatal(err)
		}
		id, _ := res.LastInsertId()
		f.exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, login_path, added_at) VALUES (?, 0, ?, 'git', 'main', '/usr/bin:/bin', 0)`, id, f.project)
	}
	clock := time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)
	f.env = team.Env{Handoff: f.handoff, Places: team.Places{Home: f.home, Project: f.project, Data: data}, Now: func() time.Time { return clock }}
	dev := team.Member{Name: "服务端研发", Role: "dev", Tool: "codex", Deliverable: "实现", Prompt: "实现"}
	if qa.Name == "" {
		qa = team.Member{Name: "独立验收", Role: "qa", Tool: "kiro", Deliverable: "验收报告", Prompt: "独立复核，只写报告。", Model: "claude-sonnet-4.5"}
	}
	ok := func(context.Context, *sql.Tx, string, team.Member) error { return nil }
	if _, err := team.Apply(f.ctx, db, team.Change{Action: "create", Name: "demo-app 研发", Project: f.project, Handoff: f.handoff, ModuleName: "账本",
		Members: []team.Member{dev, qa}}, ok); err != nil {
		t.Fatal(err)
	}
	// 这些用例从设计稿开始（方案关口关着），方案关口见 team/gates_test.go。
	_, _ = db.Exec("UPDATE ai_team SET gate_plan=0")
	ts, _ := team.List(f.ctx, db)
	f.team = ts[0]
	for _, a := range f.team.Modules[0].Members {
		if a.Role == "qa" {
			f.qa = a
		}
	}
	f.kiro, f.codex = &fakeExec{id: "kiro"}, &fakeExec{id: "codex"}
	reg := executor.NewRegistry()
	reg.Register(f.kiro)
	reg.Register(f.codex)
	f.r = New(Config{DB: db, Executors: reg, Env: func(context.Context, int64) (team.Env, error) { return f.env, nil },
		KiroSession: func(project, id string) (string, bool) {
			if f.folder != "" {
				return f.folder, true
			}
			return project, true
		},
		Home: f.home, User: "tester", TmpDir: real(t, filepath.Join(root, "tmp")), AppData: data, AppBundle: "/Applications/AgentRelay.app",
		Notice: func(_ context.Context, text string) {
			f.mu.Lock()
			f.notices = append(f.notices, text)
			f.mu.Unlock()
		}, Now: func() time.Time { return clock }, RetryAfter: time.Millisecond, Limit: time.Minute})
	t.Cleanup(f.r.Close)
	return f
}

func (f *fx) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}

func rid() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// create makes a confirmed task (自动开始) from a synthetic note.
func (f *fx) create(round int) int64 {
	f.t.Helper()
	f.n++
	rel := fmt.Sprintf("v6/handoff-%d.md", f.n)
	text := fmt.Sprintf("# 账本 · 查询与筛选\n\n- PR：#1329\n- Head SHA：%s\n- 验收依据：已批准的设计稿 v3\n- 轮次：第 %d 轮\n", synthCommit, round)
	path := filepath.Join(f.handoff, rel)
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(text), 0o600)
	_, _, sum, err := team.ReadFile(f.handoff, rel)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _, err := team.Create(f.ctx, f.db, f.env, team.Intake{TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, MemberID: f.qa.ID, File: rel, SHA: sum,
		Title: "账本 · 查询与筛选", Source: "PR #1329", Version: synthCommit, Basis: "已批准的设计稿 v3", Round: round, Deliverables: []string{"筛选接口"}, Request: rid()},
		func() (string, []byte, string, error) { return team.ReadFile(f.handoff, rel) })
	if err != nil {
		f.t.Fatal(err)
	}
	return id
}

func (f *fx) get(id int64) *team.Work {
	f.t.Helper()
	w, err := team.GetWork(f.ctx, f.db, f.team.ID, id, f.handoff)
	if err != nil {
		f.t.Fatal(err)
	}
	return w
}

// wait waits until task id is in state (and the runner let go of it).
func (f *fx) wait(id int64, state string) *team.Work {
	f.t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		w := f.get(id)
		if w.State == state && !f.r.Running(id) {
			return w
		}
		if time.Now().After(deadline) {
			f.t.Fatalf("%s is %s (%s), want %s", w.Code, w.State, w.Reason, state)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

func (f *fx) act(id int64, kind string) error {
	w := f.get(id)
	return team.Act(f.ctx, f.db, f.env, f.team.ID, team.Action{Task: id, Revision: w.Revision, Kind: kind, Request: rid()})
}

func (f *fx) noticesText() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return strings.Join(f.notices, "\n---\n")
}

// header is a report header that matches w.
func header(w *team.Work, verdict string) string {
	return fmt.Sprintf("任务：%s\n步骤：S-%d\n尝试：A-%d\n验收人：%s\n送验版本：%s\n结论：%s\n\n检查清单……\n", w.Code, w.Step.ID, w.Step.Attempt.ID, w.Step.Member.Name, w.Version, verdict)
}

// reviewer is a fake turn that writes the report where the prompt says.
func (f *fx) reviewer(session string, credits float64) func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	return func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if err := cb.OnStarted(4242, time.Now()); err != nil {
			return executor.Result{}, err
		}
		cb.OnSession(session)
		cb.OnOutput()
		w := f.get(req.Task - team.RunBase)
		if !strings.Contains(req.Prompt, w.Report) {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "no_report_path"}, nil
		}
		// The judge lets it write the report, and nothing in the project.
		if j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}, Cwd: f.project}}); j.Verdict != executor.Decline {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "project_write_allowed"}, nil
		}
		if j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindWrite, Paths: []string{w.Report}, Cwd: f.project}}); j.Verdict != executor.Accept {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "report_write_refused"}, nil
		}
		if err := os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600); err != nil {
			return executor.Result{}, err
		}
		return executor.Result{Outcome: executor.Succeeded, SessionID: session, Reply: "已写好报告。", Credits: credits, TookFromIDE: true}, nil
	}
}

// A confirmed task starts by itself in the member's own session, with the
// member's model and the team's rules (never the owner's 完全权限), and its
// report moves it to 待处理 as 「AgentRelay 执行」.
func TestAutoStartCollectsReport(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-000000000001", 1.25)
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	if !strings.Contains(w.Reason, "通过") || !strings.Contains(w.Reason, "AgentRelay 执行") {
		t.Fatalf("reason %q", w.Reason)
	}
	last := w.Artifacts[len(w.Artifacts)-1]
	if last.Kind != "report" || last.Origin != "executed" {
		t.Fatalf("report artifact %+v", last)
	}
	if w.Run == nil || w.Run.State != "ended" || w.Run.Credits != 1.25 || w.Run.Started == 0 || w.Run.Session == "" || !w.Run.TookIDE {
		t.Fatalf("run %+v", w.Run)
	}
	req := f.kiro.req(0)
	if req.FullAccess || !req.Loose || !req.ModelCheck || req.Model != "claude-sonnet-4.5" || req.Task != team.RunBase+id || req.Run != team.RunBase+w.Run.ID ||
		req.Workspace != f.project || req.SessionID != "" || !strings.Contains(req.Prompt, "独立复核，只写报告。") {
		t.Fatalf("request %+v", req)
	}
	// The session AgentRelay made is the member's 专属会话 from now on.
	var own string
	f.db.QueryRow("SELECT own_session FROM team_member WHERE id=?", f.qa.ID).Scan(&own)
	if own != "sess_aaaaaaaa-0000-4000-8000-000000000001" {
		t.Fatalf("own session %q", own)
	}
	n := f.noticesText()
	for _, want := range []string{"开始了", "谁在做", "在哪个会话", "先别在 IDE 里发消息", "做完了", "关掉这个会话的标签", "已用额度"} {
		if !strings.Contains(n, want) {
			t.Fatalf("notices lack %q:\n%s", want, n)
		}
	}
	// The next task continues that session.
	f.kiro.do = f.reviewer(own, 0.5)
	id2 := f.create(2)
	f.r.Wake()
	f.wait(id2, "pending")
	if got := f.kiro.req(1).SessionID; got != own {
		t.Fatalf("second task session %q", got)
	}
	// Idle: no event, no call.
	f.r.Wake()
	time.Sleep(50 * time.Millisecond)
	if f.kiro.calls() != 2 {
		t.Fatalf("%d calls while idle", f.kiro.calls())
	}
}

// Confirmed not sent for a passing reason: tried again at most twice, then
// it waits for the owner. 会话忙 is never tried again by itself.
func TestNotSentRetriesAndBusySession(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{}, errors.New("spawn failed")
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "ready")
	for !w.Hold {
		time.Sleep(10 * time.Millisecond)
		w = f.wait(id, "ready")
	}
	if f.kiro.calls() != 1+team.MaxAutoRetries || !strings.Contains(w.Reason, "已自动重试 2 次") {
		t.Fatalf("calls %d reason %q", f.kiro.calls(), w.Reason)
	}
	// Held: another event does not start it.
	f.r.Wake()
	time.Sleep(50 * time.Millisecond)
	if f.kiro.calls() != 3 {
		t.Fatalf("held task ran: %d", f.kiro.calls())
	}
	// 再试一次 → the session is busy in the IDE (the takeover timed out).
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Failed, ErrorCode: kiro.ErrSessionInIDE}, nil
	}
	if err := f.act(id, "dispatch"); err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	time.Sleep(100 * time.Millisecond)
	w = f.wait(id, "ready")
	if f.kiro.calls() != 4 || !w.Hold || !strings.Contains(w.Reason, "会话忙，稍后再试") {
		t.Fatalf("calls %d hold %v reason %q", f.kiro.calls(), w.Hold, w.Reason)
	}
	// A model the account cannot use: the session was never touched.
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return executor.Result{Outcome: executor.Failed, ErrorCode: kiro.ErrInvalidModel}, nil
	}
	f.act(id, "dispatch")
	f.r.Wake()
	time.Sleep(100 * time.Millisecond)
	w = f.wait(id, "ready")
	if !w.Hold || !strings.Contains(w.Reason, "会话没有动过") {
		t.Fatalf("reason %q", w.Reason)
	}
	if !strings.Contains(f.noticesText(), "没有开始") {
		t.Fatalf("no phone notice: %s", f.noticesText())
	}
}

// Sent, then the process was lost: 待核对, never sent again by itself; the
// owner either reads the report or tries again with a new attempt.
func TestUnclearIsNotResent(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		return executor.Result{Outcome: executor.Interrupted}, nil
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "unclear")
	if !strings.Contains(w.Reason, "不会自己重发") || w.Run.State != "unclear" {
		t.Fatalf("unclear %q %+v", w.Reason, w.Run)
	}
	f.r.Wake()
	time.Sleep(50 * time.Millisecond)
	if f.kiro.calls() != 1 {
		t.Fatalf("resent: %d", f.kiro.calls())
	}
	// It had written the report after all: read from the task folder.
	os.WriteFile(w.Report, []byte(header(w, "退回")), 0o600)
	if err := team.Act(f.ctx, f.db, f.env, f.team.ID, team.Action{Task: id, Revision: w.Revision, Kind: "report", FromFile: true, Request: rid()}); err != nil {
		t.Fatal(err)
	}
	if w = f.get(id); w.State != "pending" || !strings.Contains(w.Reason, "手动回填") {
		t.Fatalf("after reading %s %q", w.State, w.Reason)
	}
	// Another task: unclear, then 换一次尝试 dispatches a new attempt.
	id2 := f.create(2)
	f.r.Wake()
	w2 := f.wait(id2, "unclear")
	f.kiro.do = f.reviewer("sess_bbbbbbbb-0000-4000-8000-000000000002", 0)
	if err := f.act(id2, "retry"); err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	w3 := f.wait(id2, "pending")
	if w3.Step.Attempt.ID == w2.Step.Attempt.ID {
		t.Fatal("retry kept the old attempt")
	}
}

// 停止 interrupts at once and tells how to take over in the IDE; 恢复
// dispatches again. 暂停 lets the turn end first.
func TestStopAndPause(t *testing.T) {
	f := newFx(t, team.Member{})
	started := make(chan struct{}, 4)
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		started <- struct{}{}
		<-ctx.Done()
		return executor.Result{Outcome: executor.Cancelled, TookFromIDE: true}, nil
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	<-started
	if w := f.get(id); w.State != "running" || w.Run.State != "sent" {
		t.Fatalf("running %s %+v", w.State, w.Run)
	}
	if err := f.act(id, "stop"); err != nil {
		t.Fatal(err)
	}
	if !f.r.Stop(id) {
		t.Fatal("not running here")
	}
	w := f.wait(id, "paused")
	evs := w.Events[len(w.Events)-1].Text
	if w.Run.State != "stopped" || !strings.Contains(evs, "接管") || !strings.Contains(evs, "回到 IDE 在这个会话里发一句话") {
		t.Fatalf("stopped %+v %q", w.Run, evs)
	}
	// 恢复: checked again and dispatched once more.
	release := make(chan struct{})
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		started <- struct{}{}
		<-release
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(w.Report, []byte(header(w, "需要产品决策")), 0o600)
		return executor.Result{Outcome: executor.Succeeded}, nil
	}
	if err := f.act(id, "resume"); err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	<-started
	if err := f.act(id, "pause"); err != nil {
		t.Fatal(err)
	}
	if w := f.get(id); w.State != "running" || !w.Run.PauseAfter {
		t.Fatalf("pause stopped the turn: %s %+v", w.State, w.Run)
	}
	close(release)
	w = f.wait(id, "paused")
	if w.PausedFrom != "pending" || !strings.Contains(w.Reason, "需要产品决策") {
		t.Fatalf("paused after the turn: from %q %q", w.PausedFrom, w.Reason)
	}
	if err := f.act(id, "resume"); err != nil {
		t.Fatal(err)
	}
	if w = f.get(id); w.State != "pending" {
		t.Fatalf("resumed to %s", w.State)
	}
}

// One session (and one project folder) runs one task at a time: the second
// waits and starts when the first ends.
func TestOneTaskPerSession(t *testing.T) {
	f := newFx(t, team.Member{})
	started := make(chan int64, 4)
	release := make(chan struct{})
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		started <- req.Task - team.RunBase
		<-release
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600)
		return executor.Result{Outcome: executor.Succeeded}, nil
	}
	f.r.Start(f.ctx)
	a := f.create(1)
	f.r.Wake()
	if got := <-started; got != a {
		t.Fatalf("started %d", got)
	}
	b := f.create(2)
	f.r.Wake()
	wb := f.wait(b, "ready")
	for !strings.Contains(wb.Reason, "做完后自动开始") {
		time.Sleep(10 * time.Millisecond)
		wb = f.wait(b, "ready")
	}
	if wb.Hold || !strings.Contains(wb.Reason, team.Code(a)) {
		t.Fatalf("queued %v %q", wb.Hold, wb.Reason)
	}
	release <- struct{}{}
	if got := <-started; got != b {
		t.Fatalf("then started %d", got)
	}
	close(release)
	f.wait(a, "pending")
	f.wait(b, "pending")
}

// The member's budget: a task at its limit does not start (no call).
func TestBudget(t *testing.T) {
	f := newFx(t, team.Member{Name: "独立验收", Role: "qa", Tool: "kiro", Deliverable: "验收报告", Prompt: "复核", Model: "claude-sonnet-4.5", PerTask: 1, Daily: 2})
	f.kiro.do = f.reviewer("sess_cccccccc-0000-4000-8000-000000000003", 2.5)
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	f.wait(id, "pending")
	id2 := f.create(2)
	f.r.Wake()
	w := f.wait(id2, "ready")
	for !w.Hold {
		time.Sleep(10 * time.Millisecond)
		w = f.wait(id2, "ready")
	}
	if !strings.Contains(w.Reason, "每日上限 2") || f.kiro.calls() != 1 {
		t.Fatalf("calls %d reason %q", f.kiro.calls(), w.Reason)
	}
}

// Codex cannot write outside its sandbox: the reply that is the report is
// stored in the task folder. Codex gets no Loose and no model check.
func TestReplyAsReport(t *testing.T) {
	f := newFx(t, team.Member{Name: "codex 验收", Role: "qa", Tool: "codex", Deliverable: "验收报告", Prompt: "复核"})
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		return executor.Result{Outcome: executor.Succeeded, Reply: header(w, "通过"), SessionID: "019b0000-thread"}, nil
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	if b, err := os.ReadFile(w.Report); err != nil || !strings.Contains(string(b), "结论：通过") {
		t.Fatalf("report %v", err)
	}
	req := f.codex.req(0)
	if req.Loose || req.FullAccess || req.ModelCheck {
		t.Fatalf("codex request %+v", req)
	}
	if strings.Contains(f.noticesText(), "先别在 IDE 里发消息") {
		t.Fatal("IDE warning for Codex")
	}
}

// A restart: a dispatch recorded but not sent starts again; one sent is
// 待核对.
func TestRecover(t *testing.T) {
	f := newFx(t, team.Member{})
	claim := func(id int64) int64 {
		job, problem, err := team.Prepare(f.ctx, f.db, f.env, id, 0)
		if err != nil || problem != "" {
			t.Fatal(err, problem)
		}
		run, busy, err := team.Claim(f.ctx, f.db, f.env, job, team.Plan{Tool: "kiro", WriteDir: f.project})
		if err != nil || busy != "" || run == 0 {
			t.Fatal(err, busy, run)
		}
		return run
	}
	a := f.create(1)
	claim(a) // recorded, then AgentRelay stopped
	f.kiro.do = f.reviewer("sess_dddddddd-0000-4000-8000-000000000004", 0)
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.wait(a, "pending")
	f.r.Close() // AgentRelay stops
	b := f.create(2)
	team.Sent(f.ctx, f.db, claim(b), 4242, time.Now()) // sent, then AgentRelay stopped
	if _, unclear, err := team.Recover(f.ctx, f.db, time.Now()); err != nil || unclear != 1 {
		t.Fatal(err, unclear)
	}
	w := f.get(b)
	if w.State != "unclear" || !strings.Contains(w.Reason, "结果不明") || f.kiro.calls() != 1 {
		t.Fatalf("%s %q calls %d", w.State, w.Reason, f.kiro.calls())
	}
}

// The team's judge: reading is graded, only the report and temporary files
// may be written, anything the owner would be asked about is declined.
func TestJudge(t *testing.T) {
	root := real(t, t.TempDir())
	project := real(t, filepath.Join(root, "p"))
	report := filepath.Join(real(t, filepath.Join(root, "h")), "report-a1.md")
	tmp := real(t, filepath.Join(root, "tmp"))
	pol, err := policy.New(policy.Env{Home: root, AppDataDir: real(t, filepath.Join(root, "data")), TempDir: tmp, WorkspaceKind: policy.WorkspaceGit,
		Workspace: project, DefaultBranch: "main", Loose: true})
	if err != nil {
		t.Fatal(err)
	}
	j := &judge{pol: pol, report: report, writable: []string{tmp}}
	for _, c := range []struct {
		a    policy.Action
		want executor.Verdict
	}{
		{policy.Action{Kind: policy.KindRead, Paths: []string{filepath.Join(project, "main.go")}}, executor.Accept},
		{policy.Action{Kind: policy.KindWrite, Paths: []string{report}}, executor.Accept},
		{policy.Action{Kind: policy.KindWrite, Paths: []string{"../h/report-a1.md"}, Cwd: project}, executor.Accept},
		{policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(tmp, "scratch.txt")}}, executor.Accept},
		{policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(project, "main.go")}}, executor.Decline},
		{policy.Action{Kind: policy.KindWrite, Paths: []string{report + ".bak"}}, executor.Decline},
		{policy.Action{Kind: policy.KindDelete, Paths: []string{report, filepath.Join(project, "x")}}, executor.Decline},
		{policy.Action{Kind: policy.KindCommand, Command: "go test ./...", Cwd: project}, executor.Accept},
		{policy.Action{Kind: policy.KindCommand, Command: "git push origin HEAD", Cwd: project}, executor.Decline},
		{policy.Action{Kind: policy.KindCommand, Command: "gh pr merge 12", Cwd: project}, executor.Decline},
		{policy.Action{Kind: policy.KindCommand, Command: "sudo rm -rf /", Cwd: project}, executor.Decline},
	} {
		got := j.decide(context.Background(), executor.ActionRequest{Action: c.a})
		if got.Verdict != c.want {
			t.Errorf("%+v: %s, want %s (%s)", c.a, got.Verdict, c.want, got.Message)
		}
		if got.Verdict == executor.Decline && !strings.Contains(got.Message, "没有执行") {
			t.Errorf("%+v: message %q", c.a, got.Message)
		}
	}
}

// A session opened on the folder that holds the project (the owner's IDE
// window): kiro-cli continues it there, the prompt names the project and
// the folder, the team's rules keep reading and writing to the project and
// the report, and one write folder is still the project.
func TestParentFolderSession(t *testing.T) {
	f := newFx(t, team.Member{})
	f.exec("UPDATE team_member SET session_id='sess_77777777-7777-4777-8777-777777777777' WHERE id=?", f.qa.ID)
	parent := filepath.Dir(f.project)
	sibling := real(t, filepath.Join(parent, "projB"))
	os.WriteFile(filepath.Join(sibling, "secret.go"), []byte("package b\n"), 0o600)
	f.folder = parent
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		if req.Workspace != parent || req.Kind != executor.WorkspacePlain || req.SessionID != "sess_77777777-7777-4777-8777-777777777777" ||
			!strings.Contains(req.Prompt, "上级文件夹 "+parent) || !strings.Contains(req.Prompt, "项目："+f.project) {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "bad_request"}, nil
		}
		for _, c := range []struct {
			a    policy.Action
			want executor.Verdict
		}{
			{policy.Action{Kind: policy.KindRead, Paths: []string{filepath.Join(sibling, "secret.go")}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindRead, Paths: []string{"projB"}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindRead, Paths: []string{parent}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindRead, Paths: []string{"demo-app/README.md"}, Cwd: parent}, executor.Accept},
			{policy.Action{Kind: policy.KindRead, Paths: []string{w.Package}, Cwd: parent}, executor.Accept},
			{policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(parent, "notes.md")}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(sibling, "secret.go")}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(f.project, "main.go")}, Cwd: parent}, executor.Decline},
			{policy.Action{Kind: policy.KindCommand, Command: "git push origin HEAD", Cwd: f.project}, executor.Decline},
			{policy.Action{Kind: policy.KindWrite, Paths: []string{w.Report}, Cwd: parent}, executor.Accept},
		} {
			if j := cb.OnJudge(ctx, executor.ActionRequest{Action: c.a}); j.Verdict != c.want {
				return executor.Result{Outcome: executor.Failed, ErrorCode: fmt.Sprintf("judge_%s_%v", c.a.Kind, c.a.Paths)}, nil
			}
		}
		os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600)
		return executor.Result{Outcome: executor.Succeeded}, nil
	}
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	var dir string
	f.db.QueryRow("SELECT write_dir FROM team_run WHERE task_id=?", id).Scan(&dir)
	if dir != f.project || w.Run.Error != "" {
		t.Fatalf("write dir %q run %+v", dir, w.Run)
	}
	pkg, _ := os.ReadFile(w.Package)
	if !strings.Contains(string(pkg), "- 项目："+f.project) || !strings.Contains(string(pkg), "只在项目 "+f.project+" 里") {
		t.Fatalf("package:\n%s", pkg)
	}
	if entries, _ := os.ReadDir(sibling); len(entries) != 1 {
		t.Fatal("something was written next to the project")
	}
}

// 插一句话: what the owner said to a member waits for its next dispatch,
// goes into that prompt word for word, is recorded as carried by it, and
// is not carried again.
func TestAsideCarriedByNextDispatch(t *testing.T) {
	f := newFx(t, team.Member{})
	var read []string
	var readMember int64
	f.r.cfg.AsideRead = func(_ context.Context, member int64, title, text string) {
		readMember, read = member, append(read, title+"\n"+text)
	}
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-000000000002", 0.5)
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	if err := team.AddAside(f.ctx, f.db, f.qa.ID, "  先别等我，识别那块留个接口  ", "k1", time.Now()); err != nil {
		t.Fatal(err)
	}
	if err := team.AddAside(f.ctx, f.db, f.qa.ID, "again", "k1", time.Now()); err != nil {
		t.Fatal(err) // the same key: the same aside
	}
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	req := f.kiro.req(0)
	if !strings.Contains(req.Prompt, "## 用户插的话（原文）") || !strings.Contains(req.Prompt, "「先别等我，识别那块留个接口」") || strings.Contains(req.Prompt, "again") {
		t.Fatalf("prompt %q", req.Prompt)
	}
	as, err := team.Asides(f.ctx, f.db, f.qa.ID, 10)
	if err != nil || len(as) != 1 || as[0].Run != w.Run.ID || as[0].Task != team.Code(id) || as[0].Delivered == 0 {
		t.Fatalf("asides %+v %v", as, err)
	}
	// 读到了告诉你 (手机 ㉑): one card, the words and its answer.
	if len(read) != 1 || readMember != f.qa.ID || !strings.Contains(read[0], "读到了你插的话") || !strings.Contains(read[0], "先别等我，识别那块留个接口") || !strings.Contains(read[0], "**它的回复**") {
		t.Fatalf("read %d %q", readMember, read)
	}
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-000000000002", 0.5)
	id2 := f.create(2)
	f.r.Wake()
	f.wait(id2, "pending")
	if strings.Contains(f.kiro.req(1).Prompt, "用户插的话") || len(read) != 1 {
		t.Fatalf("an aside carried twice (%d read cards)", len(read))
	}
	var bad team.Invalid
	if err := team.AddAside(f.ctx, f.db, f.qa.ID, "  ", "k2", time.Now()); !errors.As(err, &bad) {
		t.Fatalf("empty aside: %v", err)
	}
	if err := team.AddAside(f.ctx, f.db, 99999, "hi", "k3", time.Now()); !errors.As(err, &bad) {
		t.Fatalf("unknown member: %v", err)
	}
}

// 插一句话 while the member works: once its step is done, the same session
// reads the aside in one more turn (same dispatch, credits added up)
// before the report is read; the task moves on only after that.
func TestAsideReadBeforeTheTeamMovesOn(t *testing.T) {
	f := newFx(t, team.Member{})
	var read []string
	f.r.cfg.AsideRead = func(_ context.Context, _ int64, title, text string) { read = append(read, title+"\n"+text) }
	const sid = "sess_aaaaaaaa-0000-4000-8000-000000000003"
	review := f.reviewer(sid, 0.5)
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if n == 1 {
			// The owner speaks while the step goes on.
			if err := team.AddAside(ctx, f.db, f.qa.ID, "先别交给测试，等我看一眼", "w1", time.Now()); err != nil {
				return executor.Result{}, err
			}
		}
		return review(ctx, n, req, cb)
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	if f.kiro.calls() != 2 {
		t.Fatalf("%d calls", f.kiro.calls())
	}
	second := f.kiro.req(1)
	if !strings.Contains(second.Prompt, "[AgentRelay · 用户插的话]") || !strings.Contains(second.Prompt, "「先别交给测试，等我看一眼」") ||
		!strings.Contains(second.Prompt, w.Report) || second.SessionID != sid || second.Run != f.kiro.req(0).Run {
		t.Fatalf("follow-up %+v", second)
	}
	if w.Run.Credits != 1.0 {
		t.Fatalf("credits %v", w.Run.Credits)
	}
	as, _ := team.Asides(f.ctx, f.db, f.qa.ID, 10)
	if len(as) != 1 || as[0].Run != w.Run.ID {
		t.Fatalf("asides %+v", as)
	}
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_event WHERE task_id=? AND kind='aside'", id).Scan(&n)
	if n != 1 {
		t.Fatalf("aside events %d", n)
	}
	if len(read) != 1 || !strings.Contains(read[0], "先别交给测试，等我看一眼") {
		t.Fatalf("read %q", read)
	}
}

// 资源协调 end to end: a dispatch gets its band of ports in its prompt and
// its environment; while it holds the iOS simulator another member's
// command for it is declined with who holds it; at most MaxRunning tasks
// run at once.
func TestResourcesInDispatch(t *testing.T) {
	f := newFx(t, team.Member{})
	f.r.cfg.MaxRunning = 1
	f.r.res.free = func(int) bool { return true }
	review := f.reviewer("sess_aaaaaaaa-0000-4000-8000-000000000004", 0.5)
	release := make(chan struct{})
	var refusal string
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if n == 1 {
			// Holds the simulator, then waits so a second task could start.
			cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Kind: policy.KindCommand, Command: "xcrun simctl boot X", Cwd: f.project}})
			// The other band's member, as the judge of another run sees it.
			kind, who := f.r.res.device(999, "T-9", "flutter run -d iPhone")
			refusal = kind + "|" + who
			<-release
		}
		return review(ctx, n, req, cb)
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	a := f.create(1)
	b := f.create(2)
	f.r.Wake()
	for i := 0; i < 200 && f.kiro.calls() == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond)
	if f.kiro.calls() != 1 {
		t.Fatalf("%d running at once with a cap of 1", f.kiro.calls())
	}
	first := f.kiro.req(0)
	if !strings.Contains(first.Prompt, "## 本机端口") || !strings.Contains(first.Prompt, "18100–18109") || first.Env.Ports != "18100-18109" {
		t.Fatalf("ports prompt %q env %q", first.Prompt, first.Env.Ports)
	}
	if !slices.Contains(first.KiroEnv("/k", "/s"), "AGENTRELAY_PORTS=18100-18109") {
		t.Fatal("no AGENTRELAY_PORTS")
	}
	if refusal != DeviceIOS+"|"+team.Code(a) {
		t.Fatalf("device refusal %q", refusal)
	}
	close(release)
	f.wait(a, "pending")
	f.wait(b, "pending")
	if _, who := f.r.res.device(999, "T-9", "xcrun simctl boot X"); who != "" {
		t.Fatal("the simulator was not released at the dispatch's end")
	}
}
