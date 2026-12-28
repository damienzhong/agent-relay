// Package teamrun starts AI team collaboration tasks by itself (P2.2): a
// task in 自动开始 is dispatched into its member's own session with the
// member's tool (Kiro through the Kiro executor in the shared ~/.kiro,
// Codex through codexapp, Claude Code through the claude executor), with
// the team's own permissions, model and budget. It never reads the owner's
// 完全权限, never chooses a model and never changes the member's tool.
//
// It is event driven: Wake after a task became ready, after an owner's
// action and after a dispatch ended. Nothing is polled; no model is called
// for an idle, waiting, paused or exhausted task.
package teamrun

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// Limit is how long one dispatch may run before it is stopped.
const Limit = 2 * time.Hour

// Config connects the runner to the rest of AgentRelay.
type Config struct {
	DB        *sql.DB
	Executors *executor.Registry
	// ModelReady is a custom model's name and whether it is complete, by
	// its internal ID ("" when deleted); nil: custom members are checked
	// like the CLIs.
	ModelReady func(id string) (name string, complete bool)
	// Env is a team's task environment: handoff folder, the places it
	// keeps out of, the clock and the member check.
	Env func(ctx context.Context, teamID int64) (team.Env, error)
	// KiroSession finds Kiro session id of project: the folder it was
	// opened on (the project, or a folder that contains it, which is where
	// kiro-cli must continue it); false when there is none. Nil skips the
	// check and continues in the project.
	KiroSession func(project, id string) (string, bool)
	// OwnFolder is where a member's new Kiro 专属会话 is opened for
	// project: the folder of the owner's Kiro IDE window when it contains
	// the project (the IDE lists only that folder's sessions), else the
	// project. Nil: the project.
	OwnFolder func(project string) string
	// The owner and the app, for the executor's environment and the
	// team's policy.
	Home, User, TmpDir, Lang, AppData, AppBundle string
	// Proxy is the proxy the CLI gets (the one typed in 「网络代理」, else
	// the system proxy); nil is none.
	Proxy func(context.Context) netproxy.Settings
	// Notice posts a line to the owner's notification chat (the phone);
	// nil posts nothing.
	Notice func(ctx context.Context, text string)
	// Progress posts a step that started or ended as it should (held for
	// the morning at night); nil uses Notice.
	Progress func(ctx context.Context, text string)
	// AsideRead posts that member read what the owner said to it (手机
	// ⑳㉑): the card a reply quoting it says more to it.
	AsideRead func(ctx context.Context, member int64, title, text string)
	// Result posts the card of a task whose report was accepted (the
	// checks, the gaps and 安排补验); nil posts the plain notice instead.
	Result func(ctx context.Context, c team.Card)
	// Check posts a long-term team's report as a card (交给研发, 先不管; a
	// reply quoting it adds a key result); nil posts the text by Notice
	// (over the line, night set) or Progress.
	Check func(ctx context.Context, c team.CheckCard)
	// Retro posts a retro (全部采纳, 都不要); nil posts its text as progress.
	Retro func(ctx context.Context, r team.Retro)
	// Evo posts a week's improvement plan; nil posts its text as progress.
	// Quota is the month's Kiro credits (used, limit; 0: unknown).
	Evo   func(ctx context.Context, p team.EvoPlan)
	Quota func() (used, limit float64)
	Logf  func(format string, args ...any)
	Now   func() time.Time
	// Limit replaces the Limit; RetryAfter is the wait before an
	// automatic retry of a dispatch not sent (tests make them short).
	Limit, RetryAfter time.Duration
	// MaxRunning is how many team tasks run at once; 0 is MaxRunning.
	MaxRunning int
	// 自我进化 第三段 (先给一个团队试用一天): Scope is the teams this
	// runner looks after now (nil: every team); the generation in use
	// leaves out the team on trial. Pilot is the generation on trial, a
	// second process: no releases, no improvement plan, no replay judging
	// (the generation in use does those), its own band of ports, and a
	// look at the database every Poll (the owner's actions arrive in the
	// other process).
	Scope func() team.Scope
	Pilot bool
	Poll  time.Duration
	// 团队管家 (v26 16a): ButlerNote posts what the butler did by the
	// rules (done: as progress, held at night), what it asks (ask: a card
	// with its options) and its answer to a question from the phone (qa);
	// ButlerRec posts a recommendation asked from the phone once it is
	// ready. Quiet says whether it is the night hours (asks wait for the
	// morning). ButlerEvery is how often the rules are applied (0: a
	// minute; negative: never, tests call Coordinate).
	ButlerNote  func(ctx context.Context, n team.BNote)
	ButlerRec   func(ctx context.Context, r team.Rec)
	Quiet       func() bool
	ButlerEvery time.Duration
	// Models are the models this Mac has, by tool (kiro, claude, codex),
	// from the lists already read: what the butler picks each member's
	// model from (v27 17a). nil: none known.
	Models func(ctx context.Context) map[string][]string
}

// Runner dispatches the tasks. It is safe for concurrent use.
type Runner struct {
	cfg  Config
	wake chan struct{}

	mu      sync.Mutex
	running map[int64]*live // by task
	res     *resources      // ports and devices the dispatches share
	// releases are the releases moving on here (P3), by release.
	releases map[int64]bool
	// checking are the members doing a long-term team's check now, and
	// dispatching the members a dispatch is starting or running for: a
	// member does one or the other.
	checking    map[int64]bool
	dispatching map[int64]int
	closed      bool
	ctx         context.Context
	cancel      context.CancelFunc
	wg          sync.WaitGroup
}

type live struct {
	cancel context.CancelFunc
	run    int64
}

func New(cfg Config) *Runner {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Logf == nil {
		cfg.Logf = func(string, ...any) {}
	}
	if cfg.Limit == 0 {
		cfg.Limit = Limit
	}
	if cfg.MaxRunning == 0 {
		cfg.MaxRunning = MaxRunning
	}
	if cfg.RetryAfter == 0 {
		cfg.RetryAfter = 15 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	res := newResources()
	if cfg.Pilot {
		res.base = PortBase + MaxBands*PortsPerRun
	}
	return &Runner{cfg: cfg, wake: make(chan struct{}, 1), running: map[int64]*live{}, releases: map[int64]bool{}, checking: map[int64]bool{}, dispatching: map[int64]int{}, res: res, ctx: ctx, cancel: cancel}
}

// scope is the teams the runner looks after now.
func (r *Runner) scope() team.Scope {
	if r.cfg.Scope == nil {
		return team.Scope{}
	}
	return r.cfg.Scope()
}

// Adopt takes team back after the generation on trial stopped (its
// process is gone): what it left under way is recovered like after a
// restart (a dispatch sent becomes 待核对, never sent again).
func (r *Runner) Adopt(ctx context.Context, teamID int64) {
	only := team.Scope{Only: teamID}
	if retried, unclear, err := team.RecoverIn(ctx, r.cfg.DB, r.cfg.Now(), only); err != nil {
		r.cfg.Logf("teamrun: adopt team %d: %v", teamID, err)
	} else if retried+unclear > 0 {
		r.cfg.Logf("teamrun: adopted team %d: %d not sent, %d unclear", teamID, retried, unclear)
	}
	if err := team.RecoverChecksIn(ctx, r.cfg.DB, r.cfg.Now(), only); err != nil {
		r.cfg.Logf("teamrun: adopt checks: %v", err)
	}
	if err := team.RecoverRetrosIn(ctx, r.cfg.DB, r.cfg.Now(), only); err != nil {
		r.cfg.Logf("teamrun: adopt retros: %v", err)
	}
	if _, err := team.AdvanceAllIn(ctx, r.cfg.DB, r.cfg.Env, only); err != nil {
		r.cfg.Logf("teamrun: adopt loops: %v", err)
	}
	r.Wake()
}

// Start recovers what a previous process left (a dispatch not yet sent
// goes back to 自动开始, one sent is 待核对) and starts the event loop.
func (r *Runner) Start(ctx context.Context) error {
	sc := r.scope()
	retried, unclear, err := team.RecoverIn(ctx, r.cfg.DB, r.cfg.Now(), sc)
	if err != nil {
		return err
	}
	if retried+unclear > 0 {
		r.cfg.Logf("teamrun: recovered %d not sent, %d unclear", retried, unclear)
	}
	r.recoverLoop(ctx)
	if !r.cfg.Pilot {
		r.recoverReleases(ctx)
	}
	if err := team.RecoverChecksIn(ctx, r.cfg.DB, r.cfg.Now(), sc); err != nil {
		r.cfg.Logf("teamrun: recover checks: %v", err)
	}
	if err := team.RecoverRetrosIn(ctx, r.cfg.DB, r.cfg.Now(), sc); err != nil {
		r.cfg.Logf("teamrun: recover retros: %v", err)
	}
	if !r.cfg.Pilot {
		if err := team.RecoverEvoPlans(ctx, r.cfg.DB, r.cfg.Now()); err != nil {
			r.cfg.Logf("teamrun: recover plans: %v", err)
		}
	}
	r.wg.Add(1)
	go r.loop()
	if r.cfg.ButlerEvery >= 0 {
		r.wg.Add(1)
		go r.butlerLoop()
	}
	r.Wake()
	return nil
}

// Wake makes the loop look for tasks that may start. It never blocks.
func (r *Runner) Wake() {
	select {
	case r.wake <- struct{}{}:
	default:
	}
}

// Stop interrupts task's dispatch at once; false when none runs here.
func (r *Runner) Stop(task int64) bool {
	r.mu.Lock()
	l := r.running[task]
	r.mu.Unlock()
	if l == nil {
		return false
	}
	l.cancel()
	return true
}

// Running reports whether task's dispatch runs in this process.
func (r *Runner) Running(task int64) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.running[task] != nil
}

// Close stops every dispatch (they become 待核对) and waits for them.
func (r *Runner) Close() {
	r.mu.Lock()
	r.closed = true
	r.mu.Unlock()
	r.cancel()
	r.wg.Wait()
}

func (r *Runner) loop() {
	defer r.wg.Done()
	var timer *time.Timer
	var poll <-chan time.Time
	if r.cfg.Poll > 0 {
		t := time.NewTicker(r.cfg.Poll)
		defer t.Stop()
		poll = t.C
	}
	for {
		var fire <-chan time.Time
		if timer != nil {
			fire = timer.C
		}
		select {
		case <-r.ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return
		case <-r.wake:
		case <-fire:
		case <-poll:
		}
		if timer != nil {
			timer.Stop()
			timer = nil
		}
		r.pass()
		r.passRetros()
		if !r.cfg.Pilot {
			r.passEvo(false)
		}
		// The next long-term team check: a timer, not a poll. A saved
		// goal wakes the loop, which sets it again.
		next := r.passChecks()
		if e := r.nextEvo(); next.IsZero() || e.Before(next) {
			next = e
		}
		if !next.IsZero() {
			d := next.Sub(r.cfg.Now()) + time.Second
			if d > 12*time.Hour {
				d = 12 * time.Hour // the clock may move (sleep, time zone)
			}
			timer = time.NewTimer(d)
		}
	}
}

// pass starts every task that may start now, each in its own goroutine.
func (r *Runner) pass() {
	if !r.cfg.Pilot {
		r.passReleases()
	}
	ids, err := team.Ready(r.ctx, r.cfg.DB)
	if err == nil {
		ids, err = team.InScope(r.ctx, r.cfg.DB, r.scope(), ids)
	}
	if err != nil {
		r.cfg.Logf("teamrun: ready tasks: %v", err)
		return
	}
	for _, id := range ids {
		r.mu.Lock()
		if r.running[id] == nil && len(r.running) >= r.cfg.MaxRunning {
			// 资源协调: the rest wait, in Ready's order, for one to end.
			r.mu.Unlock()
			break
		}
		busy := r.running[id] != nil || r.closed
		if !busy {
			ctx, cancel := context.WithCancel(r.ctx)
			r.running[id] = &live{cancel: cancel}
			r.wg.Add(1)
			go func(id int64) {
				defer r.wg.Done()
				defer func() {
					cancel()
					r.mu.Lock()
					delete(r.running, id)
					r.mu.Unlock()
				}()
				if r.start(ctx, id) {
					r.Wake() // a session or folder is free again
				}
			}(id)
		}
		r.mu.Unlock()
	}
}

// workspace is the project as the member's tool has it admitted.
type workspace struct {
	kind, branch, path string
	// folder is where the CLI runs: the project, or for a Kiro session
	// opened on a folder that contains the project, that folder.
	folder string
}

func (r *Runner) workspaceOf(ctx context.Context, tool, project string) (workspace, string) {
	var w workspace
	err := r.cfg.DB.QueryRowContext(ctx, `SELECT r.kind,COALESCE(r.default_branch,''),r.login_path FROM workspace_root r JOIN workspace w ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND r.real_path=? AND w.executor=? ORDER BY r.id LIMIT 1`, project, tool).Scan(&w.kind, &w.branch, &w.path)
	if errors.Is(err, sql.ErrNoRows) {
		return w, "这个项目目录还没有加到 " + toolName(tool) + " 里。请先在「连接」里为 " + toolName(tool) + " 添加它，再点「再试一次」。"
	}
	if err != nil {
		return w, "读不到项目目录的配置，请稍后再试。"
	}
	if real, err := filepath.EvalSymlinks(project); err != nil || real != project {
		return w, "项目目录不在了或已移动，请在「连接」里重新核对。"
	}
	return w, ""
}

// connected says what to do when the member's tool is not ready to run.
// A custom model member is ready when its model is complete (第 6 版:
// 连不上的能选，卡片标「待连接」): said by the model's name.
func (r *Runner) connected(ctx context.Context, tool, model string) string {
	if tool == "custom" && r.cfg.ModelReady != nil {
		name, ok := r.cfg.ModelReady(model)
		switch {
		case name == "":
			return "这位成员选的 AI 助手已经删掉了。请在「配置成员」里重新选一个，再点「再试一次」。"
		case !ok:
			return "「" + name + "」还没配完整：没填接口地址或 API key。请在「连接」里点它的「去配置」，再点「再试一次」。"
		}
		if _, ok := r.cfg.Executors.Get(executor.ID(tool)); ok {
			return ""
		}
	}
	if _, ok := r.cfg.Executors.Get(executor.ID(tool)); !ok {
		return "这台电脑上的 AgentRelay 不支持 " + toolName(tool) + "。"
	}
	var ok bool
	if err := r.cfg.DB.QueryRowContext(ctx, "SELECT EXISTS(SELECT 1 FROM executor_profile WHERE executor=? AND login_state='passed')", tool).Scan(&ok); err != nil || !ok {
		return toolName(tool) + " 还没有连上。请先在「连接」里完成 " + toolName(tool) + " 的安装和登录检查，再点「再试一次」。"
	}
	return ""
}

func toolName(t string) string {
	return map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code", "custom": "你加的模型"}[t]
}

func dayStart(t time.Time) int64 {
	y, m, d := t.Date()
	return time.Date(y, m, d, 0, 0, 0, 0, t.Location()).UnixMilli()
}

// start dispatches task id once (and again, at most team.MaxAutoRetries
// times, when it was confirmed not sent for a passing reason). It reports
// whether a dispatch was recorded (a session or folder was held).
func (r *Runner) start(ctx context.Context, id int64) bool {
	db := r.cfg.DB
	tid, err := team.TeamOf(ctx, db, id)
	if err != nil {
		return false
	}
	env, err := r.cfg.Env(ctx, tid)
	if err != nil {
		r.cfg.Logf("teamrun: env of team %d: %v", tid, err)
		return false
	}
	held := false
	auto := false
	for try := 0; ; try++ {
		job, problem, err := team.Prepare(ctx, db, env, id, dayStart(r.cfg.Now()))
		if err != nil {
			r.cfg.Logf("teamrun: prepare %s: %v", team.Code(id), err)
			return held
		}
		if job == nil {
			return held // no longer 自动开始
		}
		if job.Work.Run != nil && job.Work.Run.State == "not_sent" && job.Work.Run.Error == "restart" {
			auto = true
		}
		var ws workspace
		if problem == "" {
			problem = r.connected(ctx, job.Member.Tool, job.Member.Model)
		}
		if problem == "" {
			ws, problem = r.workspaceOf(ctx, job.Member.Tool, job.Project)
		}
		ws.folder = job.Project
		if problem == "" && job.Member.Tool == "kiro" && job.Session == "" && r.cfg.OwnFolder != nil {
			ws.folder = r.cfg.OwnFolder(job.Project)
		}
		if problem == "" && job.Member.Tool == "kiro" && job.Session != "" && r.cfg.KiroSession != nil {
			if f, ok := r.cfg.KiroSession(job.Project, job.Session); ok {
				ws.folder = f
			} else if job.Own {
				// The session AgentRelay made is gone: make a new one.
				_ = team.ForgetOwn(ctx, db, job.Member.ID, job.Session)
				job.Session = ""
			} else {
				problem = "找不到成员绑定的 Kiro 会话了（它要在项目或包含项目的上级文件夹里打开）。请在成员配置里重新选择会话，或改用专属会话。"
			}
		}
		if problem != "" {
			r.block(ctx, env, job, problem, true)
			return held
		}
		r.mu.Lock()
		checking := r.checking[job.Member.ID]
		if !checking {
			r.dispatching[job.Member.ID]++
		}
		r.mu.Unlock()
		if checking {
			// Its check wakes the loop when it ends.
			r.block(ctx, env, job, "「"+job.Member.Name+"」正在做长期团队的定期检查，查完后自动开始。", false)
			return held
		}
		out := r.dispatch(ctx, env, job, ws, auto)
		r.mu.Lock()
		if r.dispatching[job.Member.ID]--; r.dispatching[job.Member.ID] <= 0 {
			delete(r.dispatching, job.Member.ID)
		}
		r.mu.Unlock()
		held = held || out.claimed
		if out.retry && try >= team.MaxAutoRetries {
			r.block(ctx, env, job, fmt.Sprintf("已自动重试 %d 次，仍然没有发出去：%s。", team.MaxAutoRetries, out.reason), true)
			return held
		}
		if !out.retry || ctx.Err() != nil {
			return held
		}
		auto = true
		select {
		case <-ctx.Done():
			return held
		case <-time.After(r.cfg.RetryAfter):
		}
	}
}

func (r *Runner) block(ctx context.Context, env team.Env, job *team.Job, reason string, hold bool) {
	changed, err := team.Block(ctx, r.cfg.DB, env, job.Work.ID, reason, hold)
	if err != nil {
		r.cfg.Logf("teamrun: block %s: %v", job.Work.Code, err)
		return
	}
	if changed && hold {
		r.notice(ctx, "AI 团队 · "+job.Work.Code+" 没有自动开始\n"+job.Work.Title+"\n"+reason+"\n回到电脑后在「AI 团队 → 协作任务」里处理。")
	}
}

// progress posts a step that went as it should.
// asideRead tells the phone that job's member read as, with its answer.
func (r *Runner) asideRead(ctx context.Context, job *team.Job, as []team.Aside, reply string) {
	if r.cfg.AsideRead == nil {
		return
	}
	var name string
	_ = r.cfg.DB.QueryRowContext(ctx, "SELECT t.name FROM ai_team t WHERE t.id=?", job.Work.TeamID).Scan(&name)
	title, text := team.AsideRead(job.Member.Name, name, job.Work, as, reply, nil)
	r.cfg.AsideRead(context.WithoutCancel(ctx), job.Member.ID, title, text)
}

func (r *Runner) progress(ctx context.Context, text string) {
	if r.cfg.Progress != nil {
		r.cfg.Progress(context.WithoutCancel(ctx), text)
		return
	}
	r.notice(ctx, text)
}

func (r *Runner) notice(ctx context.Context, text string) {
	if r.cfg.Notice != nil {
		r.cfg.Notice(context.WithoutCancel(ctx), text)
	}
}

type outcome struct {
	claimed bool
	retry   bool // confirmed not sent, for a reason that may pass
	reason  string
}

// dispatch records one dispatch and runs it.
func (r *Runner) dispatch(ctx context.Context, env team.Env, job *team.Job, ws workspace, auto bool) outcome {
	db := r.cfg.DB
	m := job.Member
	writeDir := job.Project
	if job.WriteDir != "" {
		writeDir = job.WriteDir
	}
	plan := team.Plan{Tool: m.Tool, Session: job.Session, WriteDir: writeDir, Auto: auto}
	run, busy, err := team.Claim(ctx, db, env, job, plan)
	if err != nil {
		r.cfg.Logf("teamrun: claim %s: %v", job.Work.Code, err)
		return outcome{}
	}
	if busy != "" {
		// Queued: the run holding it wakes the loop when it ends.
		r.block(ctx, env, job, busy+" 正在用同一个会话或项目目录，它做完后自动开始。", false)
		return outcome{}
	}
	if run == 0 {
		return outcome{} // the task changed meanwhile
	}
	if err := team.Receipt(context.WithoutCancel(ctx), db, "run", run, job.Memories); err != nil {
		r.cfg.Logf("teamrun: memory receipt %s: %v", job.Work.Code, err)
	}
	r.mu.Lock()
	if l := r.running[job.Work.ID]; l != nil {
		l.run = run
	}
	r.mu.Unlock()
	ex, _ := r.cfg.Executors.Get(executor.ID(m.Tool))
	inbox := filepath.Join(r.cfg.AppData, "inbox", "team-"+strconv.FormatInt(job.Work.ID, 10))
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		r.notSent(ctx, env, job, run, "start_failed", "AgentRelay 没能准备任务目录："+err.Error(), true)
		return outcome{claimed: true}
	}
	// The policy's workspace is always the project: what may be deleted,
	// rewritten or run is graded against it, whatever folder the CLI runs
	// in. For a session opened on a folder that contains the project, only
	// the CLI's folder and its kind (a plain folder) differ.
	pe := policy.Env{Home: r.cfg.Home, AppDataDir: r.cfg.AppData, AppBundle: r.cfg.AppBundle, TempDir: r.cfg.TmpDir,
		CacheDir: executor.CacheDir(r.cfg.AppData), WorkspaceKind: policy.WorkspaceKind(ws.kind), Workspace: job.Project,
		DefaultBranch: ws.branch, Inbox: inbox, Loose: m.Tool == "kiro"}
	kind, prompt := ws.kind, job.Prompt
	if ws.folder != job.Project {
		kind = "plain"
		prompt = "注意：这个会话是在上级文件夹 " + ws.folder + " 里打开的，当前目录不是项目。\n" + prompt
	}
	// /tmp is a temporary folder like $TMPDIR (its content, not the folder).
	// A commit to compare against is exported there, never into the
	// project or its .git.
	pe.MoreTemp, pe.ExportsToTemp = []string{sharedTmp}, true
	if job.Snapshot != "" {
		// The copy of the commit under review is the reviewer's to build
		// and test in, like a temporary folder (its commands may write and
		// delete inside it; the file tools still only write the report).
		// The copy itself, and any folder containing it, is not deleted or
		// moved away, also when the handoff folder lies in $TMPDIR or /tmp.
		if real, err := filepath.EvalSymlinks(job.Snapshot); err == nil {
			pe.MoreTemp = append(pe.MoreTemp, real)
		}
		pe.Kept = []string{job.Snapshot}
	}
	// A need's step folder (and the developer's copy in it) is written by
	// its commands and file tools, but is never deleted or moved away.
	var writable []string
	for _, d := range job.Writable {
		if real, err := filepath.EvalSymlinks(d); err == nil {
			pe.MoreTemp = append(pe.MoreTemp, real)
			writable = append(writable, real)
		}
	}
	pe.Kept = append(pe.Kept, job.Keep...)
	// Kiro's output logs of this dispatch's own session (tool-outputs)
	// may be read; the session of a new 专属会话 is known once it starts.
	outputs := func(sid string) []string {
		if m.Tool != "kiro" || sid == "" {
			return nil
		}
		return sessionOutputs(r.cfg.AppData, r.cfg.Home, ws.folder, sid)
	}
	pe.Readable = outputs(job.Session)
	pol, err := policy.New(pe)
	if err != nil {
		r.notSent(ctx, env, job, run, "start_failed", "AgentRelay 没能准备这个项目的权限规则。", true)
		return outcome{claimed: true}
	}
	j := &judge{pol: pol, report: job.Report, project: job.Project, writable: []string{r.cfg.TmpDir, executor.CacheDir(r.cfg.AppData), sharedTmp},
		res: r.res, run: run, code: job.Work.Code}
	defer r.res.release(run)
	ports := ""
	if first, ok := r.res.ports(run); ok {
		ports = fmt.Sprintf("%d-%d", first, first+PortsPerRun-1)
		prompt += portsPrompt(first)
	}
	if job.Snapshot != "" {
		j.kept = []string{job.Snapshot}
	}
	j.writable = append(j.writable, job.Writable...)
	j.roots = job.Keep
	j.sid = job.Session
	j.rebuild = func(sid string) (*policy.Policy, error) {
		e := pe
		e.Readable = outputs(sid)
		return policy.New(e)
	}
	if ws.folder != job.Project {
		j.session, j.home = ws.folder, r.cfg.Home
		j.readable = []string{job.Project, job.Handoff, r.cfg.TmpDir, executor.CacheDir(r.cfg.AppData), inbox}
	}
	var proxy netproxy.Settings
	if r.cfg.Proxy != nil {
		proxy = r.cfg.Proxy(ctx)
	}
	req := executor.Request{
		Task: team.RunBase + job.Work.ID, Run: team.RunBase + run, Workspace: ws.folder, Kind: executor.WorkspaceKind(kind),
		Inbox: inbox, SessionID: job.Session, Prompt: prompt,
		Env: executor.Env{Path: ws.path, Home: r.cfg.Home, User: r.cfg.User, TmpDir: r.cfg.TmpDir, Lang: r.cfg.Lang,
			DataDir: r.cfg.AppData, Proxy: proxy, Ports: ports},
		Project: job.Project, MoreWritable: writable,
		Model: m.Model, Effort: m.Effort, OwnModel: true,
		// The team's own rules: never the owner's 完全权限. Kiro continues
		// the member's session in the shared ~/.kiro, which only 「和 IDE
		// 一样」 runs do; the judge below keeps it to the package's rules.
		FullAccess: false, Loose: m.Tool == "kiro", ModelCheck: m.Tool == "kiro",
	}
	rctx, cancel := context.WithTimeout(ctx, r.cfg.Limit)
	defer cancel()
	var sentMu sync.Mutex
	sent := false
	var lastWrite time.Time
	var lastStep string
	cb := executor.Callbacks{
		Started: func(pid int, at time.Time) error {
			if err := team.Sent(context.WithoutCancel(ctx), db, run, pid, at); err != nil {
				return err
			}
			sentMu.Lock()
			sent = true
			sentMu.Unlock()
			r.started(ctx, job, ws.folder, at)
			return nil
		},
		Step: func(s executor.Step) {
			sentMu.Lock()
			lastStep = strings.TrimSpace(s.Text)
			sentMu.Unlock()
		},
		Output: func() {
			now := r.cfg.Now()
			sentMu.Lock()
			skip := now.Sub(lastWrite) < 5*time.Second
			if !skip {
				lastWrite = now
			}
			step := lastStep
			sentMu.Unlock()
			if !skip {
				_ = team.Activity(context.WithoutCancel(ctx), db, run, now, step)
			}
		},
		Judge: j.decide,
		Session: func(sid string) {
			j.setSession(sid)
			if sid != job.Session {
				_ = team.SetSession(context.WithoutCancel(ctx), db, run, sid, job.Own)
			}
		},
	}
	res, runErr := ex.Run(rctx, req, cb)
	sentMu.Lock()
	wasSent := sent
	sentMu.Unlock()
	if res.SessionID != "" && res.SessionID != job.Session {
		_ = team.SetSession(context.WithoutCancel(ctx), db, run, res.SessionID, job.Own)
	}
	bg := context.WithoutCancel(ctx)
	_, stopNow, _ := team.Flags(bg, db, run)
	if !wasSent {
		// Nothing reached the CLI: confirmed not sent.
		code, reason, hold, retry := notSentReason(res, runErr, m)
		if stopNow || ctx.Err() != nil {
			code, hold, retry = "stopped", true, false
		}
		if retry && job.Own && code == kiro.ErrResumeFailed { // codexapp.CodeResume and claude.CodeResume are the same
			_ = team.ForgetOwn(bg, db, m.ID, job.Session)
		}
		if stopNow {
			reason = "你停止了这次派发，它还没有发出去"
		}
		if res.TookFromIDE && res.GaveBack {
			reason += "。会话已还给 IDE"
		} else if res.TookFromIDE {
			reason += "。会话没能还给 IDE：回到 IDE 在这个会话里发一句话即可恢复（先关掉标签再从会话列表打开）"
		}
		r.notSent(bg, env, job, run, code, reason, hold)
		return outcome{claimed: true, retry: retry && !hold, reason: reason}
	}
	// It was sent. kiro-cli refusing the session or failing to load it at
	// its start is still not sent: the prompt never reached the model.
	if runErr == nil && res.Outcome == executor.Failed && (res.ErrorCode == kiro.ErrSessionInIDE || res.ErrorCode == kiro.ErrResumeFailed) {
		code, reason, hold, retry := notSentReason(res, nil, m)
		if retry && job.Own {
			_ = team.ForgetOwn(bg, db, m.ID, job.Session)
		}
		r.notSent(bg, env, job, run, code, reason, hold)
		return outcome{claimed: true, retry: retry && !hold, reason: reason}
	}
	// A custom model's use is its tokens (design: 预算按 tokens 计), kept in
	// the same column the CLIs' credits go to.
	used := func(res executor.Result) float64 {
		if m.Tool == "custom" {
			return float64(res.InputTokens + res.OutputTokens)
		}
		return res.Credits
	}
	credits, tookIDE := used(res), res.TookFromIDE
	if len(job.Asides) > 0 && runErr == nil && res.Outcome == executor.Succeeded {
		// Carried in this dispatch's prompt: it read them.
		if as, err := team.AsidesByID(bg, db, job.Asides); err == nil && len(as) > 0 {
			r.asideRead(bg, job, as, res.Reply)
		}
	}
	if runErr == nil && res.Outcome == executor.Succeeded && !stopNow && rctx.Err() == nil {
		// The owner said something to the member while it worked (插一句话):
		// the same session reads it in one more turn before the report is
		// read, so the team does not move on before the member read it.
		as, err := team.TakeAsides(bg, db, env, run)
		if err != nil {
			r.cfg.Logf("teamrun: asides %s: %v", job.Work.Code, err)
		}
		if len(as) > 0 {
			again := req
			again.Prompt = team.AsideFollowUp(as, job.Report, nil)
			if res.SessionID != "" {
				again.SessionID = res.SessionID
			}
			cb2 := cb
			cb2.Started = func(pid int, at time.Time) error { return team.Resent(context.WithoutCancel(ctx), db, run, pid, at) }
			first := res
			res, runErr = ex.Run(rctx, again, cb2)
			if runErr == nil && res.Outcome == executor.Succeeded {
				r.asideRead(bg, job, as, res.Reply)
			}
			credits += used(res)
			tookIDE = tookIDE || res.TookFromIDE
			_, stopNow, _ = team.Flags(bg, db, run)
			if runErr == nil && res.Outcome != executor.Succeeded && !stopNow && rctx.Err() == nil {
				// The turn with the asides did not finish: the step's own
				// turn stands.
				res = first
			}
			if res.SessionID != "" && res.SessionID != job.Session {
				_ = team.SetSession(bg, db, run, res.SessionID, job.Own)
			}
		}
	}
	if runErr == nil && res.Outcome == executor.Succeeded && !stopNow && rctx.Err() == nil {
		// Only the report's header is wrong: ask the same session once to
		// fix it, as part of this dispatch (same run, same judge, credits
		// added up).
		fix, err := team.FixRequest(bg, db, env, run, res.Reply)
		if err != nil {
			r.cfg.Logf("teamrun: report fix %s: %v", job.Work.Code, err)
		}
		if fix != "" {
			if n, err := team.FixNote(bg, db, run, r.cfg.Now(), r.quiet()); err != nil {
				r.cfg.Logf("teamrun: butler note of %s: %v", job.Work.Code, err)
			} else if n != nil {
				r.postNote(bg, *n)
			}
			again := req
			again.Prompt = fix
			if res.SessionID != "" {
				again.SessionID = res.SessionID
			}
			cb2 := cb
			cb2.Started = func(pid int, at time.Time) error { return team.Resent(context.WithoutCancel(ctx), db, run, pid, at) }
			first := res
			res, runErr = ex.Run(rctx, again, cb2)
			credits += used(res)
			tookIDE = tookIDE || res.TookFromIDE
			_, stopNow, _ = team.Flags(bg, db, run)
			if runErr == nil && res.Outcome != executor.Succeeded && !stopNow && rctx.Err() == nil {
				// The fix turn did not finish: the first turn's report
				// stands, End says it is still wrong.
				res = first
			}
			if res.SessionID != "" && res.SessionID != job.Session {
				_ = team.SetSession(bg, db, run, res.SessionID, job.Own)
			}
		}
	}
	e := team.Ending{Reply: res.Reply, Credits: credits, Code: res.ErrorCode, TookIDE: tookIDE, GaveBack: res.GaveBack, Refused: j.refused}
	switch {
	case runErr != nil:
		e.Kind, e.Reason, e.Code = "unclear", "AgentRelay 和 "+toolName(m.Tool)+" 的连接中途断了", "run_error"
	case res.Outcome == executor.Succeeded:
		e.Kind = "done"
	case res.Outcome == executor.Cancelled && stopNow:
		e.Kind = "stopped"
	case res.Outcome == executor.Cancelled && errors.Is(rctx.Err(), context.DeadlineExceeded):
		e.Kind, e.Reason = "failed", fmt.Sprintf("超过 %s 还没做完，已停下", durationText(r.cfg.Limit))
	case res.Outcome == executor.Cancelled:
		e.Kind, e.Reason = "unclear", "AgentRelay 退出时这一轮还没做完，已停下"
	case res.Outcome == executor.Interrupted:
		e.Kind, e.Reason = "unclear", "没能确认 "+toolName(m.Tool)+" 的进程已经停下"
	case res.Outcome == executor.Failed:
		e.Kind, e.Reason = "failed", failReason(res.ErrorCode, m.Tool)
		if res.ErrorDetail != "" {
			// An error kiro-cli did not name: what it said, to judge a retry.
			e.Reason += "（" + toolName(m.Tool) + " 原话：" + res.ErrorDetail + "）"
		}
	default:
		e.Kind, e.Reason = "unclear", "这一轮停在了等确认的状态"
	}
	out, err := team.End(bg, db, env, run, e)
	if err != nil {
		r.cfg.Logf("teamrun: end %s: %v", job.Work.Code, err)
		return outcome{claimed: true}
	}
	where := ""
	if m.Tool == "kiro" {
		sid := job.Session
		if res.SessionID != "" {
			sid = res.SessionID
		}
		where = findText(ws.folder, sid)
	}
	r.ended(bg, env, job, out, e, j.refused, where)
	return outcome{claimed: true}
}

// sharedTmp is /tmp's real path: an AI team dispatch may write and delete
// what is inside it, as in $TMPDIR.
const sharedTmp = "/private/tmp"

// sessionOutputs are where Kiro keeps the output logs of session sid
// opened on folder: under the KIRO_HOME of the runs like the IDE (the
// application data's kiro-home-ide, whose sessions link to ~/.kiro's) and
// in ~/.kiro itself.
func sessionOutputs(appData, home, folder, sid string) []string {
	rel := filepath.Join("sessions", idesessions.HashDir(folder), sid, "tool-outputs")
	return []string{filepath.Join(appData, "kiro-home-ide", rel), filepath.Join(home, ".kiro", rel)}
}

func (r *Runner) notSent(ctx context.Context, env team.Env, job *team.Job, run int64, code, reason string, hold bool) {
	if err := team.NotSent(ctx, r.cfg.DB, env, run, code, reason, hold); err != nil {
		r.cfg.Logf("teamrun: not sent %s: %v", job.Work.Code, err)
		return
	}
	if hold {
		r.notice(ctx, "AI 团队 · "+job.Work.Code+" 没有开始\n"+job.Work.Title+"\n"+reason+"\n回到电脑后在「AI 团队 → 协作任务」里处理。")
	}
}

// findText is where the owner finds a Kiro session in the IDE: the window
// of the folder it was opened on, its session list.
func findText(folder, session string) string {
	t := "在 Kiro IDE 里打开文件夹 " + folder + " 的窗口，在会话列表里找"
	if session != "" {
		t += "「…" + session[max(0, len(session)-6):] + "」"
	} else {
		t += "这个新会话"
	}
	return t
}

func (r *Runner) started(ctx context.Context, job *team.Job, folder string, at time.Time) {
	m := job.Member
	where := "新的专属会话"
	if job.Session != "" {
		where = "会话 " + job.Session
	}
	text := "AI 团队 · " + job.Work.Code + " 开始了\n" + job.Work.Title +
		"\n**谁在做**：" + m.Name + "（" + team.Assistant(m.Tool, m.Model) + " · " + m.ModelText() + "）" +
		"\n**在哪个会话**：" + where +
		"\n**开始时间**：" + at.In(time.Local).Format("01-02 15:04")
	if h := team.FlowHint(ctx, r.cfg.DB, job.Work); h != "" {
		text += "\n" + h
	}
	if m.Tool == "kiro" {
		text += "\n**到哪里找**：" + findText(folder, job.Session) +
			"\nAI 团队正在使用这个会话，先别在 IDE 里发消息。"
	}
	r.progress(ctx, text)
}

func (r *Runner) ended(ctx context.Context, env team.Env, job *team.Job, out team.Result, e team.Ending, refused int, where string) {
	need := job.Work.SourceKind == "need"
	if need && job.Work.Step.Kind == team.StepDesign && team.Delegated(ctx, r.cfg.DB, job.Work.Step.ID) {
		// 交给它定的事 answered the questions: its card was posted.
		r.Wake()
		return
	}
	if need && out.State == "pending" && job.Work.Step.Kind == team.StepDesign && r.cfg.Result != nil {
		// A design version (or the product member's questions) waits for
		// the owner: the design card, its buttons naming the version.
		c, err := team.DesignCard(ctx, r.cfg.DB, env, job.Work.ID)
		if err == nil {
			if refused > 0 {
				c.Add(fmt.Sprintf("有 %d 个动作超出团队权限，已拦下。", refused))
			}
			r.cfg.Result(context.WithoutCancel(ctx), c)
			return
		}
		r.cfg.Logf("teamrun: design card %s: %v", job.Work.Code, err)
	}
	if need && (team.IsLoopStep(job.Work.Step.Kind)) {
		r.loopEnded(ctx, env, job, out, refused)
		return
	}
	if need && out.State == "pending" && job.Work.Step.Kind == team.StepDevelop && r.cfg.Result != nil {
		// A product version waits for the owner's experience: the product
		// card, its buttons naming the version. Recorded first: a restart
		// before it is posted posts it then (once).
		_ = team.CardPending(ctx, r.cfg.DB, job.Work.ID, job.Work.Step.ID, "product", r.cfg.Now().UnixMilli())
		c, err := team.ProductCard(ctx, r.cfg.DB, env, job.Work.ID)
		c.Step = job.Work.Step.ID
		if err == nil {
			if refused > 0 {
				c.Add(fmt.Sprintf("有 %d 个动作超出团队权限，已拦下。", refused))
			}
			r.cfg.Result(context.WithoutCancel(ctx), c)
			return
		}
		r.cfg.Logf("teamrun: product card %s: %v", job.Work.Code, err)
	}
	if (!need || job.Work.Step.Kind == team.StepTest) && out.State == "pending" && r.cfg.Result != nil {
		// The report was accepted: the card of its checks and gaps.
		c, err := team.ResultCard(ctx, r.cfg.DB, env, job.Work.ID)
		if err == nil {
			if refused > 0 {
				c.Add(fmt.Sprintf("有 %d 个动作超出团队权限，已拦下。", refused))
			}
			if where != "" {
				c.Add("**到哪里找**：" + where)
			}
			r.cfg.Result(context.WithoutCancel(ctx), c)
			return
		}
		r.cfg.Logf("teamrun: result card %s: %v", job.Work.Code, err)
	}
	head := map[string]string{"pending": "做完了", "waiting": "做完了，报告待回填", "paused": "停下了", "unclear": "结果待核对"}[out.State]
	if need && out.State == "pending" {
		head = "研发交付了，等你体验"
	}
	if head == "" {
		head = "结束了"
	}
	text := "AI 团队 · " + job.Work.Code + " " + head + "\n" + job.Work.Title + "\n" + out.Text
	switch {
	case e.Credits > 0 && job.Member.Tool == "custom":
		text += "\n**已用 token**：" + strconv.FormatFloat(e.Credits, 'f', 0, 64)
	case e.Credits > 0:
		text += "\n**已用额度**：" + strings.TrimSuffix(strings.TrimRight(strconv.FormatFloat(e.Credits, 'f', 2, 64), "0"), ".")
	}
	if refused > 0 {
		text += fmt.Sprintf("\n有 %d 个动作超出团队权限，已拦下。", refused)
	}
	if where != "" {
		text += "\n**到哪里找**：" + where
	}
	if out.State == "pending" && refused == 0 {
		r.progress(ctx, text)
		return
	}
	r.notice(ctx, text)
}

func durationText(d time.Duration) string {
	if d >= time.Hour && d%time.Hour == 0 {
		return fmt.Sprintf("%d 小时", d/time.Hour)
	}
	return fmt.Sprintf("%d 分钟", d/time.Minute)
}

// notSentReason maps a run that never reached the CLI: the everyday reason,
// whether it waits for the owner (hold) and whether it may be tried again
// by itself (retry: a passing problem).
func notSentReason(res executor.Result, runErr error, m team.Member) (code, reason string, hold, retry bool) {
	tool := team.Assistant(m.Tool, m.Model)
	if runErr != nil {
		return "start_failed", tool + " 没能启动", false, true
	}
	code = res.ErrorCode
	switch code {
	case kiro.ErrSessionInIDE:
		return code, "会话忙，稍后再试：这个会话在 Kiro IDE 里正在生成，或被别的程序占用。AgentRelay 等到超时也没有接手，没有打断它。等它停下后点「再试一次」", true, false
	case kiro.ErrInvalidModel:
		model := m.Model
		if model == "" {
			model = "默认模型"
		}
		return code, "「" + model + "」不在 Kiro 账号现在的模型列表里（不走代理时列表里没有 Claude 模型），会话没有动过。请检查网络代理，或在成员配置里换一个模型", true, false
	case kiro.ErrModelList:
		return code, "读不到 Kiro 的模型列表，可能是网络或代理没连上。会话没有动过", false, true
	case kiro.ErrResumeFailed: // the same code as codexapp.CodeResume and claude.CodeResume
		if m.Session == "" {
			return code, "原来的专属会话接不上了，改用新的专属会话", false, true
		}
		return code, "成员绑定的会话接不上了。请在成员配置里重新选择会话，或改用专属会话", true, false
	case kiro.ErrConnectionReset:
		return code, "和 Kiro 服务的连接断了", false, true
	}
	if res.Outcome == executor.Cancelled {
		return "cancelled", "派发在开始前被取消了", true, false
	}
	if res.NeedsOwner != "" {
		return code, ownerText(res.NeedsOwner, tool), true, false
	}
	if t := failReason(code, m.Tool); t != "" {
		return code, t, true, false
	}
	return code, tool + " 没能开始", true, false
}

func ownerText(o executor.OwnerReason, tool string) string {
	switch o {
	case executor.LoginExpired:
		return tool + " 的登录失效了，请在「连接」里重新登录"
	case executor.VersionUnverified:
		return tool + " 的版本变了，还没经过 AgentRelay 验证，请在「连接」里重新检查"
	case executor.GuardSelfcheckFailed:
		return tool + " 的安全检查（钩子自检）没通过，请在「连接」里重新检查"
	case executor.ConfigCheckFailed:
		return tool + " 的配置检查没通过，请在「连接」里重新检查"
	case executor.DependencyMissing:
		return "找不到 " + tool + " 了，可能被删除或被安全软件隔离"
	}
	return tool + " 现在用不了"
}

// failReason is the everyday reason of an executor error code.
func failReason(code, tool string) string {
	if t := kiro.Reason(code); t != "" && tool == "kiro" {
		return t
	}
	switch code {
	case codexapp.CodeUsageLimit: // claude.CodeUsageLimit too
		return toolName(tool) + " 的用量到上限了"
	case codexapp.CodeTurnFailed: // claude.CodeTurnFailed too
		return toolName(tool) + " 这一轮失败了"
	case codexapp.CodeExited, claude.CodeExited:
		return toolName(tool) + " 中途退出了"
	case codexapp.CodeProtocol: // claude.CodeProtocol too
		return toolName(tool) + " 的回应不对"
	case codexapp.CodeTurnInterrupted:
		return "Codex 自己中断了这一轮"
	case claude.CodeNetwork:
		return "Claude Code 连不上网络"
	case claude.CodeModel: // codexapp.CodeModel too
		return "你的 " + toolName(tool) + " 账号用不了这位成员的模型（模型 ID 可能填错了），请在成员的「模型与强度」里换一个"
	}
	if code == "" {
		return toolName(tool) + " 这一轮没有正常结束"
	}
	return toolName(tool) + " 运行出错（" + code + "）"
}

// loopEnded follows a test, fix or recheck dispatch of a need (P2.3.4): the
// loop moves on (a fix, a recheck, the developer, or why fixing stops);
// a step it made is told and started; a need that now waits for the owner
// gets its result card (recorded first, posted once). No AI here.
func (r *Runner) loopEnded(ctx context.Context, env team.Env, job *team.Job, out team.Result, refused int) {
	db := r.cfg.DB
	id := job.Work.ID
	made, err := team.Advance(ctx, db, env, id)
	if err != nil {
		r.cfg.Logf("teamrun: advance %s: %v", job.Work.Code, err)
	}
	w, err := team.GetWork(ctx, db, job.Work.TeamID, id, env.Handoff)
	if err != nil {
		return
	}
	if made && w.Step.ID != job.Work.Step.ID {
		what := map[string]string{team.StepFix: "开始隔离修复", team.StepRecheck: "开始复验", team.StepDevelop: "交给研发了"}[w.Step.Kind]
		text := "AI 团队 · " + w.Code + " " + what + "\n" + w.Title
		for i := len(w.Events) - 1; i >= 0; i-- {
			if k := w.Events[i].Kind; k == "fix" || k == "recheck" || k == "to_dev" || k == "supplement" {
				text += "\n" + w.Events[i].Text
				break
			}
		}
		if refused > 0 {
			text += fmt.Sprintf("\n有 %d 个动作超出团队权限，已拦下。", refused)
			r.notice(ctx, text)
		} else {
			r.progress(ctx, text)
		}
		r.Wake()
		return
	}
	if w.State != "pending" && w.State != "unclear" {
		r.notice(ctx, "AI 团队 · "+w.Code+" "+w.Label+"\n"+w.Title+"\n"+out.Text)
		return
	}
	r.postAssess(ctx, env, w.ID, w.Step.ID)
}

// postAssess posts the result card of task's check step, once.
func (r *Runner) postAssess(ctx context.Context, env team.Env, task, step int64) {
	// 发布前要我看 关着: merged and tagged by itself (once per assessment).
	if d, err := team.AutoRelease(ctx, r.cfg.DB, env, task); err != nil {
		r.cfg.Logf("teamrun: auto release %s: %v", team.Code(task), err)
	} else if d.Text != "" && d.Done {
		r.progress(ctx, team.Code(task)+"："+d.Text)
	} else if d.Text != "" {
		r.notice(ctx, team.Code(task)+"："+d.Text)
		if d.Done {
			r.Wake()
		}
	}
	if r.cfg.Result == nil || team.CardWasPosted(ctx, r.cfg.DB, step, "assess") {
		return
	}
	c, ok, err := team.AssessCard(ctx, r.cfg.DB, env, task)
	if err != nil || !ok {
		if err != nil {
			r.cfg.Logf("teamrun: result card %s: %v", team.Code(task), err)
		}
		return
	}
	_ = team.CardPending(ctx, r.cfg.DB, task, c.Step, "assess", r.cfg.Now().UnixMilli())
	r.cfg.Result(context.WithoutCancel(ctx), c)
}

// recoverLoop runs at start: needs whose loop step ended just before the
// restart move on, and the cards recorded but never posted are posted
// (once: a card is marked when posted).
func (r *Runner) recoverLoop(ctx context.Context) {
	db := r.cfg.DB
	sc := r.scope()
	if _, err := team.AdvanceAllIn(ctx, db, r.cfg.Env, sc); err != nil {
		r.cfg.Logf("teamrun: advance at start: %v", err)
	}
	if r.cfg.Result == nil {
		return
	}
	cards, err := team.UnpostedCards(ctx, db)
	if err != nil {
		r.cfg.Logf("teamrun: cards at start: %v", err)
		return
	}
	for _, u := range cards {
		if !sc.Has(u.Team) {
			continue
		}
		env, err := r.cfg.Env(ctx, u.Team)
		if err != nil {
			continue
		}
		switch u.Kind {
		case "product":
			c, err := team.ProductCard(ctx, db, env, u.Task)
			if err == nil {
				c.Step = u.Step
				r.cfg.Result(context.WithoutCancel(ctx), c)
			}
		case "assess":
			if c, ok, err := team.AssessCard(ctx, db, env, u.Task); err == nil && ok && c.Step == u.Step {
				r.cfg.Result(context.WithoutCancel(ctx), c)
			}
		}
	}
	// A loop step that waits for the owner but whose card was never even
	// recorded (stopped between the report and the card).
	rows, err := db.QueryContext(ctx, `SELECT t.id,t.team_id FROM team_task t JOIN team_step s ON s.id=(SELECT MAX(id) FROM team_step WHERE task_id=t.id)
 WHERE t.source_kind='need' AND t.state IN ('pending','unclear') AND s.kind IN ('acceptance','fix','recheck')
 AND NOT EXISTS (SELECT 1 FROM team_card c WHERE c.step_id=s.id AND c.kind='assess')`)
	if err != nil {
		return
	}
	type pair struct{ id, team int64 }
	var list []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.id, &p.team) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	for _, p := range list {
		if !sc.Has(p.team) {
			continue
		}
		if env, err := r.cfg.Env(ctx, p.team); err == nil {
			w, err := team.GetWork(ctx, db, p.team, p.id, env.Handoff)
			if err == nil {
				r.postAssess(ctx, env, p.id, w.Step.ID)
			}
		}
	}
}

// Releases (P3): the runner moves approved releases on step by step (the
// release program does each step; no model is called), and posts each
// release's cards once.

// passReleases starts every release that may move on, each in its own
// goroutine, and posts the cards that are due.
func (r *Runner) passReleases() {
	r.releaseCards(r.ctx)
	ids, err := team.ReleasesToRun(r.ctx, r.cfg.DB)
	if err != nil {
		r.cfg.Logf("teamrun: releases: %v", err)
		return
	}
	for _, id := range ids {
		r.mu.Lock()
		busy := r.releases[id] || r.closed
		if !busy {
			r.releases[id] = true
			r.wg.Add(1)
			go func(id int64) {
				defer r.wg.Done()
				defer func() {
					r.mu.Lock()
					delete(r.releases, id)
					r.mu.Unlock()
				}()
				r.runRelease(r.ctx, id)
			}(id)
		}
		r.mu.Unlock()
	}
}

// runRelease runs release id's steps until it waits.
func (r *Runner) runRelease(ctx context.Context, id int64) {
	db := r.cfg.DB
	var teamID int64
	if err := db.QueryRowContext(ctx, "SELECT team_id FROM team_release WHERE id=?", id).Scan(&teamID); err != nil {
		return
	}
	env, err := r.cfg.Env(ctx, teamID)
	if err != nil {
		r.cfg.Logf("teamrun: release env: %v", err)
		return
	}
	for ctx.Err() == nil {
		more, err := team.RunRelease(ctx, db, env, id)
		if err != nil {
			r.cfg.Logf("teamrun: release %d: %v", id, err)
			return
		}
		if !more {
			break
		}
	}
	r.releaseCards(context.WithoutCancel(ctx))
}

// releaseCards posts each release's card its state calls for, once: the
// card is recorded first and marked when posted (by Result).
func (r *Runner) releaseCards(ctx context.Context) {
	if r.cfg.Result == nil {
		return
	}
	db := r.cfg.DB
	rows, err := db.QueryContext(ctx, "SELECT id,team_id FROM team_release WHERE state NOT IN ('approved','running','cancelled') ORDER BY id")
	if err != nil {
		return
	}
	type pair struct{ id, team int64 }
	var list []pair
	for rows.Next() {
		var p pair
		if rows.Scan(&p.id, &p.team) == nil {
			list = append(list, p)
		}
	}
	rows.Close()
	for _, p := range list {
		rel, err := team.ReleaseByID(ctx, db, p.id)
		if err != nil {
			continue
		}
		kind := team.ReleaseCardKind(rel)
		if kind == "" || !team.ReleaseCardPending(ctx, db, p.id, kind, r.cfg.Now().UnixMilli()) {
			continue
		}
		r.postReleaseCard(ctx, p.team, p.id, kind)
	}
}

func (r *Runner) postReleaseCard(ctx context.Context, teamID, id int64, kind string) {
	env, err := r.cfg.Env(ctx, teamID)
	if err != nil {
		return
	}
	c, err := team.ReleaseCard(ctx, r.cfg.DB, env, id, false)
	if err != nil {
		r.cfg.Logf("teamrun: release card %d: %v", id, err)
		return
	}
	c.Step = 0
	c.Code = kind
	r.cfg.Result(context.WithoutCancel(ctx), c)
}

// recoverReleases runs at start: a write action under way when AgentRelay
// stopped becomes unclear (never sent again); the cards recorded but not
// posted are posted (notices only: nothing is run again).
func (r *Runner) recoverReleases(ctx context.Context) {
	db := r.cfg.DB
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT team_id FROM team_release")
	if err != nil {
		return
	}
	var teams []int64
	for rows.Next() {
		var t int64
		if rows.Scan(&t) == nil {
			teams = append(teams, t)
		}
	}
	rows.Close()
	for _, t := range teams {
		if env, err := r.cfg.Env(ctx, t); err == nil {
			if _, err := team.RecoverReleases(ctx, db, env); err != nil {
				r.cfg.Logf("teamrun: recover releases: %v", err)
			}
			break // RecoverReleases covers every team's releases
		}
	}
	if r.cfg.Result == nil {
		return
	}
	due, err := team.UnpostedReleaseCards(ctx, db)
	if err != nil {
		return
	}
	for id, kinds := range due {
		var t int64
		if db.QueryRowContext(ctx, "SELECT team_id FROM team_release WHERE id=?", id).Scan(&t) != nil {
			continue
		}
		rel, err := team.ReleaseByID(ctx, db, id)
		if err != nil {
			continue
		}
		for _, k := range kinds {
			if k == team.ReleaseCardKind(rel) {
				r.postReleaseCard(ctx, t, id, k)
			}
		}
	}
}

// Post posts a phone card now (a release's confirm card, asked for by a
// tap); nothing is recorded or run.
func (r *Runner) Post(ctx context.Context, c team.Card) {
	if r.cfg.Result != nil {
		r.cfg.Result(context.WithoutCancel(ctx), c)
	}
}
