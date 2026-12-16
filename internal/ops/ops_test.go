package ops

import (
	"agentrelay/internal/kirousage"
	"context"
	"database/sql"
	"errors"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

type clock struct {
	mu sync.Mutex
	t  time.Time
}

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Set(t time.Time) {
	c.mu.Lock()
	c.t = t
	c.mu.Unlock()
}

func (c *clock) Advance(d time.Duration) { c.Set(c.Now().Add(d)) }

type recorder struct {
	mu  sync.Mutex
	all []scheduler.Reply
}

func (r *recorder) Notify(_ context.Context, n scheduler.Intent) {
	if rep, ok := n.(scheduler.Reply); ok {
		r.mu.Lock()
		r.all = append(r.all, rep)
		r.mu.Unlock()
	}
}

func (r *recorder) texts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []string
	for _, rep := range r.all {
		out = append(out, rep.Text)
	}
	return out
}

// fakeProbe reports what its maps say.
type fakeProbe struct {
	mu   sync.Mutex
	exec map[task.Executor]string
	git  string
	runs int
}

func (p *fakeProbe) Executor(_ context.Context, ex task.Executor, _, _ string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.runs++
	return p.exec[ex]
}

func (p *fakeProbe) Git(context.Context) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.git
}

func (p *fakeProbe) set(ex task.Executor, why, git string) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.exec = map[task.Executor]string{ex: why}
	p.git = git
}

// resumer is the scheduler's ResumeLine: the store's, recorded.
type resumer struct {
	store *task.Store
	mu    sync.Mutex
	ids   []int64
}

func (r *resumer) ResumeLine(ctx context.Context, id int64) (bool, error) {
	res, err := r.store.ResumeLine(ctx, id)
	r.mu.Lock()
	r.ids = append(r.ids, id)
	r.mu.Unlock()
	return res.Changed, err
}

// fixture: binding 1 (Lark, chat-a) on Kiro, binding 2 (DingTalk, chat-b)
// on Codex, both lines active; workspace 1 is a git workspace.
type fixture struct {
	t        *testing.T
	ctx      context.Context
	db       *sql.DB
	store    *task.Store
	clock    *clock
	rec      *recorder
	probe    *fakeProbe
	lines    *resumer
	settings Settings
	usage    func() (*kirousage.Usage, error)
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	f := &fixture{t: t, ctx: context.Background(), db: db, clock: &clock{t: time.Date(2026, 12, 7, 8, 50, 0, 0, time.UTC)},
		rec: &recorder{}, probe: &fakeProbe{}, settings: Settings{NotifyBinding: 1}}
	f.store = task.New(db, f.clock.Now)
	f.lines = &resumer{store: f.store}
	f.sql(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (1, 'lark', 'synthetic', 'app-a', 'kc-a', 'owner-a', 'chat-a', 0), (2, 'dingtalk', 'synthetic', 'app-b', 'kc-b', 'owner-b', 'chat-b', 0)`)
	f.sql(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (1, 'kiro', 'repo', '', 'plain', 'plain', '', 0)`)
	f.sql(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
		VALUES (1, 0, '/synthetic/repo', 'git', 'main', 0)`)
	f.sql(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
		VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kiro-home', 'passed', 'passed', 'passed', 0),
		       (2, 'codex', '/synthetic/codex', '0.174.0', '/synthetic/.codex', 'passed', 'passed', 'passed', 0)`)
	f.sql(`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
		VALUES (1, 1, 1, 1, 'verified', 'active', 0), (2, 2, 2, 1, 'verified', 'active', 0)`)
	return f
}

func (f *fixture) ops(requeued int) *Ops {
	f.t.Helper()
	o, err := New(Config{DB: f.db, Store: f.store, Lines: f.lines, Notifier: f.rec, Probe: f.probe, Requeued: requeued,
		Settings: func() Settings { return f.settings }, Usage: f.usage, Now: f.clock.Now, Location: time.UTC})
	if err != nil {
		f.t.Fatal(err)
	}
	return o
}

func (f *fixture) sql(query string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(query, args...); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
}

func (f *fixture) line(id int64) string {
	f.t.Helper()
	var state string
	var reason sql.NullString
	if err := f.db.QueryRow(`SELECT line_state, pause_reason FROM setup_profile WHERE id=?`, id).Scan(&state, &reason); err != nil {
		f.t.Fatal(err)
	}
	if reason.Valid {
		return state + "(" + reason.String + ")"
	}
	return state
}

func (f *fixture) check(o *Ops) {
	f.t.Helper()
	if err := o.Check(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) beat(o *Ops) {
	f.t.Helper()
	if err := o.Beat(f.ctx); err != nil {
		f.t.Fatal(err)
	}
}

// The guard test of design「数据模型」ops_state.missing_key: three checks
// that miss the same dependency alert once and leave the line paused with
// dependency_missing; once it is back the owner hears it once and the line
// is active again, with its queued round started.
func TestMissingDependencyAlertsOnceAndRecovers(t *testing.T) {
	f := newFixture(t)
	o := f.ops(0)
	f.probe.set(task.Kiro, ProblemMissing, "")
	for i := 0; i < 3; i++ {
		f.check(o)
		f.clock.Advance(10 * time.Minute)
	}
	texts := f.rec.texts()
	if len(texts) != 1 {
		t.Fatalf("%d notices: %q", len(texts), texts)
	}
	for _, want := range []string{"kiro-cli 找不到了", "受影响的线路已暂停接单：Lark → Kiro", "程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过"} {
		if !strings.Contains(texts[0], want) {
			t.Fatalf("notice lacks %q:\n%s", want, texts[0])
		}
	}
	if got := f.line(1); got != "paused(dependency_missing)" {
		t.Fatalf("Kiro line %s", got)
	}
	if got := f.line(2); got != "active" {
		t.Fatalf("Codex line %s", got)
	}
	if got := f.str(`SELECT missing_key FROM ops_state`); got != "kiro" {
		t.Fatalf("missing_key %q", got)
	}
	// A message that arrived meanwhile waits in the queue of a task.
	f.sql(`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
		VALUES (1, 1, 'lark', 1, 1, 'kiro', 1, 1, 'message', 0, 0)`)
	f.sql(`INSERT INTO round (task_id, kind, state, created_at) VALUES (1, 'follow_up', 'queued', 0)`)

	f.probe.set(task.Kiro, "", "")
	f.check(o)
	f.check(o)
	texts = f.rec.texts()
	if len(texts) != 2 || texts[1] != "依赖已恢复，这些线路已恢复接单：Lark → Kiro。" {
		t.Fatalf("notices %q", texts)
	}
	if got := f.line(1); got != "active" {
		t.Fatalf("Kiro line %s after recovery", got)
	}
	if got := f.str(`SELECT state FROM round WHERE task_id=1`); got != "accepted" {
		t.Fatalf("queued round %s after recovery", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type IN ('line_paused', 'line_resumed') AND target='dependency_missing'`); n != 2 {
		t.Fatalf("%d line audit rows", n)
	}
}

// A different combination alerts again; git missing pauses every line,
// and a line paused for another reason keeps it.
func TestMissingCombinationChanges(t *testing.T) {
	f := newFixture(t)
	o := f.ops(0)
	if _, err := f.store.PauseLine(f.ctx, 2, task.PauseLoginExpired); err != nil {
		t.Fatal(err)
	}
	f.probe.set(task.Kiro, "版本 3.9.0 不在已验证的版本里", "")
	f.check(o)
	f.probe.set(task.Kiro, "版本 3.9.0 不在已验证的版本里", ProblemNoDevTools)
	f.check(o)
	f.check(o)
	texts := f.rec.texts()
	if len(texts) != 2 || !strings.Contains(texts[1], "git 用不了") || !strings.Contains(texts[1], "钉钉 → Codex、Lark → Kiro") {
		t.Fatalf("notices %q", texts)
	}
	if got := f.str(`SELECT missing_key FROM ops_state`); got != "git,kiro" {
		t.Fatalf("missing_key %q", got)
	}
	if got := f.line(2); got != "paused(login_expired)" {
		t.Fatalf("Codex line %s", got)
	}
	f.probe.set(task.Kiro, "", "")
	f.check(o)
	if got, l2 := f.line(1), f.line(2); got != "active" || l2 != "paused(login_expired)" {
		t.Fatalf("lines after recovery: %s, %s", got, l2)
	}
	// Without git workspaces git is not checked at all.
	f.sql(`UPDATE workspace SET removed_at=1`)
	f.probe.set(task.Kiro, "", ProblemNoDevTools)
	f.check(o)
	if got := f.line(1); got != "active" || len(f.rec.texts()) != 3 {
		t.Fatalf("line %s, notices %q", got, f.rec.texts())
	}
}

// Without a notification chat nothing is recorded, so the owner still
// hears it once there is one.
func TestAlertWaitsForNotificationChat(t *testing.T) {
	f := newFixture(t)
	f.settings = Settings{}
	o := f.ops(0)
	f.probe.set(task.Codex, ProblemNotExecutable, "")
	f.check(o)
	if got := f.line(2); got != "paused(dependency_missing)" || len(f.rec.texts()) != 0 {
		t.Fatalf("line %s, notices %q", got, f.rec.texts())
	}
	f.settings = Settings{NotifyBinding: 1}
	f.check(o)
	f.rec.mu.Lock()
	all := append([]scheduler.Reply(nil), f.rec.all...)
	f.rec.mu.Unlock()
	if len(all) != 1 || !strings.Contains(all[0].Text, "codex 不能执行了") || all[0].Chat.ChatID != "chat-a" ||
		all[0].Kind != scheduler.ReplyNotice || all[0].ReplyTo != "" {
		t.Fatalf("notices %+v", all)
	}
}

// The guard test of ops_state.heartbeat_at: a heartbeat gap of 6 minutes
// is kept in ops_state for the next task card and sends nothing, one of 4
// minutes is not kept; a later gap replaces one not told yet; the 已上线
// card of a restart counts the requeued rounds.
func TestHeartbeatGap(t *testing.T) {
	f := newFixture(t)
	o := f.ops(0)
	f.beat(o) // the first start ever: nothing to compare with
	for i := 0; i < 3; i++ {
		f.clock.Advance(time.Minute)
		f.beat(o)
	}
	f.clock.Advance(4 * time.Minute)
	f.beat(o)
	if got := f.str(`SELECT COALESCE(offline_from, '') FROM ops_state`); got != "" {
		t.Fatalf("gap kept after 4 minutes: %s", got)
	}
	before := f.clock.Now()
	f.clock.Advance(6 * time.Minute)
	f.beat(o)
	after := f.clock.Now()
	f.clock.Advance(time.Minute)
	f.beat(o)
	if texts := notOnline(f.rec.texts()); len(texts) != 0 {
		t.Fatalf("notices %q", texts)
	}
	gap, ok, err := f.store.TakeOfflineGap(f.ctx)
	if err != nil || !ok || !gap.From.Equal(before) || !gap.To.Equal(after) {
		t.Fatalf("gap %+v %v %v, want %v → %v", gap, ok, err, before, after)
	}
	if _, ok, _ := f.store.TakeOfflineGap(f.ctx); ok {
		t.Fatal("the gap was told twice")
	}
	// Two gaps before a task: the later one is kept.
	f.clock.Advance(10 * time.Minute)
	f.beat(o)
	before = f.clock.Now()
	f.clock.Advance(20 * time.Minute)
	f.beat(o)
	if gap, ok, _ := f.store.TakeOfflineGap(f.ctx); !ok || !gap.From.Equal(before) || gap.To.Sub(gap.From) != 20*time.Minute {
		t.Fatalf("gap %+v %v", gap, ok)
	}
	// Stopped for 2 hours 5 minutes, restarted with 3 rounds requeued.
	f.clock.Advance(125 * time.Minute)
	o2 := f.ops(3)
	f.beat(o2)
	f.clock.Advance(time.Minute)
	f.beat(o2)
	all := f.rec.texts()
	if last := all[len(all)-1]; !strings.HasPrefix(last, "AgentRelay 已在这台 Mac 上线。发 /status 看现在的状态。\n后台停之前没做完的 3 个任务已重新排队，接着做。") {
		t.Fatalf("started %q", last)
	}
	if texts := notOnline(all); len(texts) != 0 {
		t.Fatalf("notices %q", texts)
	}
	if gap, ok, _ := f.store.TakeOfflineGap(f.ctx); !ok || gap.To.Sub(gap.From) != 125*time.Minute {
		t.Fatalf("gap after the restart %+v %v", gap, ok)
	}
	if got := f.count(`SELECT heartbeat_at FROM ops_state`); int64(got) != f.clock.Now().UnixMilli() {
		t.Fatalf("heartbeat_at %d", got)
	}
}

func TestDuration(t *testing.T) {
	for d, want := range map[time.Duration]string{
		6 * time.Minute: "6 分钟", 59*time.Minute + 40*time.Second: "1 小时", 90 * time.Minute: "1 小时 30 分钟",
		49 * time.Hour: "2 天 1 小时", 72 * time.Hour: "3 天",
	} {
		if got := Duration(d); got != want {
			t.Errorf("Duration(%v) = %q, want %q", d, got, want)
		}
	}
}

// The guard test of ops_state.daily_sent_on: the daily status goes out
// with the first check from 9:00, once; a restart does not send it again
// that day; the next day it goes out again.
func TestDailyStatusOncePerDay(t *testing.T) {
	f := newFixture(t)
	f.settings = Settings{NotifyBinding: 1, DailyStatus: true}
	now := f.clock.Now()
	// One task in the last 24 hours with 1.25 Kiro credits; one older.
	f.sql(`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
		VALUES (1, 1, 'lark', 1, 1, 'kiro', 1, 1, 'message', 0, ?), (2, 2, 'lark', 1, 1, 'kiro', 1, 1, 'message', 0, ?)`,
		now.Add(-2*time.Hour).UnixMilli(), now.Add(-48*time.Hour).UnixMilli())
	f.sql(`INSERT INTO round (id, task_id, kind, state, created_at) VALUES (1, 1, 'initial', 'done', ?), (2, 2, 'initial', 'done', ?)`,
		now.Add(-2*time.Hour).UnixMilli(), now.Add(-48*time.Hour).UnixMilli())
	f.sql(`INSERT INTO run (round_id, task_id, kind, state, credits, ended_at, created_at)
		VALUES (1, 1, 'start', 'succeeded', 1.25, ?, 0), (2, 2, 'start', 'succeeded', 7, ?, 0)`,
		now.Add(-time.Hour).UnixMilli(), now.Add(-47*time.Hour).UnixMilli())
	o := f.ops(0)
	f.check(o) // 8:50
	if texts := f.rec.texts(); len(texts) != 0 {
		t.Fatalf("notices before 9:00: %q", texts)
	}
	f.clock.Advance(15 * time.Minute) // 9:05
	f.check(o)
	f.clock.Advance(10 * time.Minute)
	f.check(o)
	texts := f.rec.texts()
	if len(texts) != 1 {
		t.Fatalf("%d notices: %q", len(texts), texts)
	}
	want := "**过去 24 小时**：派活 1 次，做完 1 次，花费 1.25 credits\n**接单**：开着\n**线路**：\n· 钉钉 → Codex：可以接单\n· Lark → Kiro：可以接单\n**依赖**：都在"
	if texts[0] != want {
		t.Fatalf("daily status:\n%s\nwant\n%s", texts[0], want)
	}
	f.clock.Advance(20 * time.Minute)
	f.check(f.ops(0)) // restarted at 9:35
	if n := len(f.rec.texts()); n != 1 {
		t.Fatalf("%d notices after the restart", n)
	}
	f.clock.Set(time.Date(2026, 12, 8, 9, 1, 0, 0, time.UTC))
	f.check(f.ops(0))
	if n := len(f.rec.texts()); n != 2 {
		t.Fatalf("%d notices the next day", n)
	}
	// Turned off: nothing.
	f.settings.DailyStatus = false
	f.clock.Set(time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC))
	f.check(o)
	if n := len(f.rec.texts()); n != 2 {
		t.Fatalf("%d notices with the daily status off", n)
	}
}

// The daily status's hour is a setting, and it carries the month's Kiro
// credits when they can be read (查不到 otherwise).
func TestDailyStatusHourAndQuota(t *testing.T) {
	f := newFixture(t)
	f.settings = Settings{NotifyBinding: 1, DailyStatus: true, DailyHour: 20}
	var u *kirousage.Usage
	f.usage = func() (*kirousage.Usage, error) {
		if u == nil {
			return nil, errors.New("synthetic: no login")
		}
		return u, nil
	}
	f.clock.Set(time.Date(2026, 12, 7, 19, 55, 0, 0, time.UTC))
	f.check(f.ops(0))
	if n := len(f.rec.texts()); n != 0 {
		t.Fatalf("%d notices before 20:00", n)
	}
	f.clock.Set(time.Date(2026, 12, 7, 20, 5, 0, 0, time.UTC))
	f.check(f.ops(0))
	texts := f.rec.texts()
	if len(texts) != 1 || !strings.Contains(texts[0], "**Kiro 额度**：查不到\n") {
		t.Fatalf("at 20:05: %q", texts)
	}
	for _, c := range []struct {
		u    kirousage.Usage
		want string
	}{
		{kirousage.Usage{Used: 9577.6, Limit: 10000}, "已用 9577.6 / 10000（96%）"},
		{kirousage.Usage{Used: 25004.58, Limit: 10000}, "已用 25004.6 / 10000（250%）"},
	} {
		u = &c.u
		if got := f.ops(0).quotaLine([]line{{executor: task.Kiro}}); got != c.want {
			t.Errorf("%+v: %q, want %q", c.u, got, c.want)
		}
	}
	if got := f.ops(0).quotaLine([]line{{executor: task.Codex}}); got != "" {
		t.Errorf("without a Kiro line: %q", got)
	}
}

// Run beats and checks at once, then on its tickers, until ctx ends.
func TestRun(t *testing.T) {
	f := newFixture(t)
	o, err := New(Config{DB: f.db, Store: f.store, Lines: f.lines, Notifier: f.rec, Probe: f.probe,
		Settings: func() Settings { return f.settings }, Now: f.clock.Now, HeartbeatEvery: 5 * time.Millisecond, CheckEvery: 5 * time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan error, 1)
	go func() { done <- o.Run(ctx) }()
	deadline := time.Now().Add(10 * time.Second)
	for {
		f.probe.mu.Lock()
		runs := f.probe.runs
		f.probe.mu.Unlock()
		if runs >= 6 || time.Now().After(deadline) {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if f.probe.runs < 6 || f.str(`SELECT COALESCE(heartbeat_at, '') FROM ops_state`) == "" {
		t.Fatalf("probe runs %d", f.probe.runs)
	}
}

func (f *fixture) count(query string, args ...any) int {
	f.t.Helper()
	var n int
	if err := f.db.QueryRow(query, args...).Scan(&n); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return n
}

func (f *fixture) str(query string, args ...any) string {
	f.t.Helper()
	var v sql.NullString
	if err := f.db.QueryRow(query, args...).Scan(&v); err != nil {
		f.t.Fatalf("%s: %v", query, err)
	}
	return v.String
}

// notOnline drops the startup card, which every start sends.
func notOnline(ts []string) []string {
	var out []string
	for _, t := range ts {
		if !strings.HasPrefix(t, "AgentRelay 已在这台 Mac 上线") {
			out = append(out, t)
		}
	}
	return out
}

// The status lines (kiro-bridge's status card) in the daily status and
// 已上线: the proxy, the model, Kiro IDE, the power, then the rest.
func TestStatusFacts(t *testing.T) {
	f := newFixture(t)
	f.settings = Settings{NotifyBinding: 1, DailyStatus: true}
	on := true
	facts := Facts{Proxy: "127.0.0.1:7890", Model: "claude-opus-5.5", IDE: &on, Power: "接着电源，电量 100%"}
	o := f.ops(0)
	o.cfg.Facts = func(context.Context) Facts { return facts }
	lines := []line{{executor: task.Kiro}}
	st, err := o.status(f.ctx, f.clock.Now(), lines)
	want := "**代理**：开着（127.0.0.1:7890）\n**模型**：claude-opus-5.5\n**Kiro IDE**：开着\n**电源**：接着电源，电量 100%\n**过去 24 小时**：派活 0 次，做完 0 次\n"
	if err != nil || st != want {
		t.Fatalf("status:\n%s\nwant\n%s (%v)", st, want, err)
	}
	off := false
	facts = Facts{AutoModel: true, IDE: &off, WorkSites: "3 个站点，2 个已登录；jobs 要登录"}
	st, _ = o.status(f.ctx, f.clock.Now(), lines)
	for _, w := range []string{"**代理**：没开", "**模型**：自动选", "**Kiro IDE**：没开", "**工作站点**：3 个站点，2 个已登录；jobs 要登录\n"} {
		if !strings.Contains(st, w) {
			t.Errorf("status lacks %q:\n%s", w, st)
		}
	}
	if st, _ = o.status(f.ctx, f.clock.Now(), []line{{executor: task.Codex}}); strings.Contains(st, "**模型**") || strings.Contains(st, "Kiro") {
		t.Errorf("Codex only: %s", st)
	}
}

// Right after a start the first read of the credits has not ended: the
// line is left out rather than said unknown.
func TestQuotaLineBeforeTheFirstRead(t *testing.T) {
	f := newFixture(t)
	f.usage = func() (*kirousage.Usage, error) { return nil, nil }
	if got := f.ops(0).quotaLine([]line{{executor: task.Kiro}}); got != "" {
		t.Fatalf("before the first read: %q", got)
	}
}
