// Package scheduler runs tasks on top of internal/task: it starts every new
// task at once (no concurrency limit), queues follow-ups, runs the
// executors directly in each task's workspace (no copy), judges their
// actions (Policy, then approvals with the round grant, PushProxy for
// pushes and PRs), applies the owner's decisions, stops and time limits,
// recovers after a
// restart, and tells a Notifier what the owner should see. Inbound events
// come from the IM adapters through Handle; the router parses them.
//
// Every state change is a conditional update in internal/task; the
// scheduler only keeps what lives in memory: the runs it is executing, the
// steps shown on cards and the Codex judges waiting for a decision.
package scheduler

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/proc"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/task"
)

// PushProxy performs approved pushes and PRs (*pushproxy.Proxy).
type PushProxy interface {
	Run(ctx context.Context, req pushproxy.Request) (pushproxy.Result, error)
}

// Sessions answers /list and /use and replies to IDE completion pushes
// (task 18). The scheduler only routes to it.
type Sessions interface {
	// List answers /list in chat; the list goes out as ReplySessions.
	List(ctx context.Context, chat Chat) (SessionList, error)
	// Use answers /use <n> and a /list card's 接着做: import the picked
	// session of the chat's /list cache as a new task with
	// task.Store.ImportSession (dedupKey is the event's; the intake and line
	// checks happen there) and return the reply text.
	Use(ctx context.Context, chat Chat, pick SessionPick, dedupKey string) (string, error)
	// FromNotice imports the IDE session of a completion push the owner
	// replied to, the same way. The scheduler then submits the reply as the
	// new task's first round (with the event's dedup key). taskID 0 means
	// nothing was imported; reply says why.
	FromNotice(ctx context.Context, chat Chat, session, dedupKey string) (taskID int64, reply string, err error)
	// Resume answers an IDE push's 在手机上接着做 (task 29): import its
	// session like FromNotice, with no first round; the session the chat's
	// current task came from is not taken over again (a second tap).
	Resume(ctx context.Context, chat Chat, session, dedupKey string) (reply string, err error)
}

// SessionPrompts is implemented by a Sessions that prepares the runs of
// an imported session's task (task 18): when the session could not be
// continued, the first round gets the original's last turns. Prompt returns the run's prompt (unchanged for
// any other run) and the notes for the round's card. It is called just
// before the executor starts, outside the sandbox.
type SessionPrompts interface {
	Prompt(ctx context.Context, info task.RunInfo, workspace, prompt string) (string, []string)
}

// SessionTitles is implemented by a Sessions that can tell the title of
// the session a run resumes (Kiro's session.json title, as the IDE shows
// it), "" when unknown. The automatic model choice gives it to the
// classifier, as kiro-bridge did.
type SessionTitles interface {
	SessionTitle(ctx context.Context, exec task.Executor, session string) string
}

// SessionSettings is implemented by a Sessions that can tell the model
// and effort a session runs with in the IDE (Kiro's session.json modelId
// and effortLevel), "" each when unknown. A task that took over an IDE
// session (/use, 在手机上接着做) goes on with them, as the IDE would.
type SessionSettings interface {
	SessionSettings(ctx context.Context, exec task.Executor, session string) (model, effort string)
}

// TaskCleaner is implemented by a Sessions that keeps something per task
// (task 18: the Codex fork of an imported thread). The daily cleanup calls
// TaskCleaned for every task without a new round for IdlePeriod; it must
// do nothing when there is nothing left to clean.
type TaskCleaner interface {
	TaskCleaned(ctx context.Context, taskID int64) error
}

// Attachments receives the owner's files and sends the files the AI's
// final reply names (*attachments.Service, design「附件」).
type Attachments interface {
	// Stage downloads a message's files before the message is routed (its
	// task may not have a number yet) and returns the manifest stored on
	// the round, with the files it could not take.
	Stage(ctx context.Context, job attachments.StageJob) attachments.Staged
	// Discard drops what Stage kept for a message that made no round.
	Discard(manifest string)
	// Receive moves a round's staged files into the task's inbox just
	// before the round's first run starts, records them and returns their
	// paths; again for a replay, it returns the same files.
	Receive(ctx context.Context, job attachments.ReceiveJob) (attachments.Received, error)
	// Send checks and sends the files a done round's reply names, under
	// the task card, and returns the reply without those lines.
	Send(ctx context.Context, job attachments.SendJob) (attachments.SendResult, error)
	// CleanupStaging removes staged files whose round never started.
	CleanupStaging(now time.Time) (int, error)
}

// Config wires a Scheduler. Store, Executors, Notifier and AppData are
// required.
type Config struct {
	Store     *task.Store
	Executors *executor.Registry
	Notifier  Notifier
	PushProxy PushProxy // nil: approved pushes are reported as not performed
	Sessions  Sessions  // nil until task 18: /list, /use answer ReplyUnavailable
	// Memory is what a new session carries from 技能与记忆 (the global
	// rules, and the team's when the workspace is a team's project), with
	// its receipt kept for round; "" when there is nothing. Nil: none.
	Memory func(ctx context.Context, workspace string, round int64) string
	// WorkSiteWrite answers a work site write from this Mac (允许 / 不允许
	// in the notification chat) and says what happened; nil: there are none.
	WorkSiteWrite func(ctx context.Context, id int64, approve bool) string
	// TeamTask answers a button of an AI team result card (查看证据,
	// 安排补验 …, option is one of im.TeamOption's) for collaboration task
	// id: the reply's title and text, and whether it offers the steps and
	// 稍后处理. request is the event's dedup key, binding the binding the
	// tap came through (the gate checked its owner and private chat). Nil:
	// there are none.
	TeamTask func(ctx context.Context, id int64, option, request string, binding int64) (title, text string, more bool)
	// TeamCard is the collaboration task of a team card by its platform
	// message id (0: not one); TeamWord does a fixed word (暂停、继续、取消、
	// 先做、进度) on one, without a model. Nil: replies to team cards are
	// ordinary messages.
	TeamCard func(ctx context.Context, platformID string) int64
	// Menu answers the bot menu's 总览 (overview), 等你拍板 (pending) and
	// 额度 (quota) locally; nil: 现在查不到.
	Menu func(ctx context.Context, key string) string
	// Remember records 「记住：…」 (text, the owner's whole message quote)
	// as a global rule and says what it did; nil answers that it cannot.
	Remember func(ctx context.Context, text, quote string) string
	// Skill reports whether a "/" word that is no command (「/architect」)
	// names a skill the owner turned on: the message then goes to the AI.
	// Nil: every such word gets the help.
	Skill func(ctx context.Context, word string) bool
	// TeamWord's text is the reply's words (the change of a need when the
	// word is 「change」: a reply that is no fixed word).
	TeamWord func(ctx context.Context, id int64, word, request, said string) (title, text string, change bool)
	// TeamMember answers 进会话看 (option w-watch on task id's card), the
	// buttons of a member's session card (m-…, id the member) and 看看 X
	// (option look, said the name): a member's session card (member), or
	// the members to choose from ("id:name" each, a card with a button
	// per member). Local, no AI.
	TeamMember func(ctx context.Context, id int64, option, request, said string) (title, text string, member int64, choices []string)
	// Butler answers a message for a team's butler (「骑牛记：…」, 手机 ⑦⑨):
	// ok false when the message is not one (it goes on as a message).
	// request is the event's dedup key (a redelivery does nothing again).
	Butler func(ctx context.Context, text, request string) (title, reply string, ok bool)
	// WorkSiteCodeWanted reports whether the owner's message is the
	// one-time code a work site login waits for; WorkSiteCode gives it
	// there and says what happened. Nil: no login ever waits for one.
	WorkSiteCodeWanted func(text string) bool
	WorkSiteCode       func(ctx context.Context, text string) string
	Attachments        Attachments // nil: files are neither received nor sent, the reply goes out as it is

	// AppData is the application data directory (its real path). Inboxes
	// live under it.
	AppData string
	// KiroHome is the dedicated KIRO_HOME; the daily cleanup removes the
	// agent configuration of idle tasks there. Empty skips that.
	KiroHome string
	// KiroIDEHome is the KIRO_HOME of the runs that share the owner's
	// sessions (kiro.Executor.IDEHome); its agent files are cleaned too.
	KiroIDEHome string
	AppBundle   string // the app's actual location, for Policy; may be empty
	Home        string // the owner's home directory
	User        string
	TmpDir      string // the real path of the owner's $TMPDIR
	Lang        string
	Git         string // git for AgentRelay's own calls; empty is "git"
	// AddWorkspace is 「/ws 项目名」 for a project that is not a workspace
	// yet: it finds the folder by name or path and adds it as a workspace
	// of exec, returning its ID; an error of type interface{ Owner()
	// string } says why to the owner. Nil leaves /ws to the workspaces
	// already added.
	AddWorkspace func(ctx context.Context, exec task.Executor, query string) (int64, error)
	// Quota is the Kiro account's credits for a Kiro round's result card
	// (kirousage.Usage.Text of the cached read); nil or "" leaves it out.
	Quota func() string
	// Proxy is the system proxy, read when a run starts (netproxy.System)
	// and given to its executor process, the automatic model choice and
	// the handoff. Nil is no proxy.
	Proxy func(context.Context) netproxy.Settings
	// StatusLines are the daily status's facts /status adds (the proxy,
	// the model, Kiro IDE, the power, the credits, the past 24 hours, the
	// dependencies; ops.Ops.StatusLines), labels in **bold**; nil or ""
	// leaves them out.
	StatusLines func(ctx context.Context) string
	// ModelName is a custom model's name by its internal ID, read each
	// time /status is shown (第 6 版: 只出现名字). Nil or "": 已删除的 AI 助手.
	ModelName func(id string) string
	// ProxyState tells whether that proxy is down now (netproxy.Watch);
	// with Options.ProxyFallback set, Kiro runs then go out without it on
	// that model. Nil: never down.
	ProxyState func(context.Context) netproxy.State
	// SetProxyFallback saves the owner's stand-in model chosen in chat
	// ("" 不换); nil answers that it cannot be changed here.
	SetProxyFallback func(ctx context.Context, model string) error
	// WorkSites is 工作站点 for a run's policy when it is on (nil: off);
	// nil leaves it out.
	WorkSites func() *policy.WorkSites
	// Egress starts the outbound limit of a run (internal/egress) when it
	// is on: settings are the run's proxy through it, stop ends it. on is
	// false when the limit is off; an error keeps the run from starting.
	// Nil: no limit.
	Egress func(ctx context.Context, r EgressRun) (settings netproxy.Settings, stop func(), on bool, err error)

	// Now is the Store's clock; nil is time.Now.
	Now func() time.Time
	// Reap stops a leftover executor process of the previous instance,
	// found by Recover from the PID and start time recorded on its run.
	// Nil uses internal/proc: when that PID still has that start time, its
	// process group gets SIGTERM, then SIGKILL.
	Reap func(pid int, started time.Time) error
	// TickInterval is how often Run checks approvals and time limits; 0 is
	// 15 seconds.
	TickInterval time.Duration
	// Options returns the console's settings the scheduler follows (the
	// session handoff, the automatic model choice); nil is Options{}
	// with its defaults.
	Options func() Options
	// Logf gets diagnostics: codes and IDs, never prompts or commands.
	Logf func(format string, args ...any)
}

// Scheduler is safe for concurrent use. New, then Recover once, then Run in
// the background and Handle for every admitted event.
type Scheduler struct {
	teams  TeamFinder // the judgment's teams (SetTeams), under teamsMu
	cfg    Config
	store  *task.Store
	now    func() time.Time
	ctx    context.Context // the parent of every run
	cancel context.CancelFunc
	wg     sync.WaitGroup
	poll   time.Duration // how often a waiting Codex judge rereads its approval
	// rootOf finds the executor process a process belongs to
	// (proc.RootOf; tests replace it).
	rootOf func(pid int) (int, bool, error)

	mu          sync.Mutex
	closed      bool
	stopping    bool                // StopIntake: nothing starts, what arrives stays pending
	runs        map[int64]*runState // runs being executed, by run ID
	waitSlot    []int64             // runs waiting for a slot (Options.MaxRuns), first come first
	rounds      map[int64]*roundMem // what cards show, by round ID
	waiters     map[int64]chan struct{}
	tasks       map[int64]*sync.Mutex // finishing a run versus stop and timeout
	inboxes     map[int64]*sync.Mutex // preparing a task's run versus the daily cleanup removing its inbox
	plans       map[int64]proxyPlan   // approved-later pushes, by approval ID
	undelivered map[int64][]string    // messages Codex never got, by task ID
	modelList   modelCache            // the Kiro account's models, for the automatic choice
	gitConfig   sync.Once

	noRoundGrant atomic.Bool // SetRoundGrant(false)

	// approvalLocks serialise announcing a new approval (approvalCreated)
	// with applying its decision (decided), by round ID, so the decision's
	// card updates always come after the announcement's.
	approvalLocks map[int64]*sync.Mutex
}

// New checks cfg and returns a Scheduler.
func New(cfg Config) (*Scheduler, error) {
	switch {
	case cfg.Store == nil || cfg.Executors == nil || cfg.Notifier == nil:
		return nil, errors.New("scheduler: Store, Executors and Notifier are required")
	case !filepath.IsAbs(cfg.AppData) || !filepath.IsAbs(cfg.Home):
		return nil, errors.New("scheduler: AppData and Home must be absolute paths")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Reap == nil {
		cfg.Reap = reapLeftover
	}
	if cfg.TickInterval <= 0 {
		cfg.TickInterval = 15 * time.Second
	}
	ctx, cancel := context.WithCancel(context.Background())
	return &Scheduler{
		cfg: cfg, store: cfg.Store, now: cfg.Now, ctx: ctx, cancel: cancel, poll: 2 * time.Second, rootOf: proc.RootOf,
		runs: map[int64]*runState{}, rounds: map[int64]*roundMem{}, waiters: map[int64]chan struct{}{},
		tasks: map[int64]*sync.Mutex{}, inboxes: map[int64]*sync.Mutex{}, plans: map[int64]proxyPlan{},
		undelivered: map[int64][]string{},
	}, nil
}

// Close stops every run without recording an outcome: the processes are
// cancelled and reaped by their executors, and the runs stay running in
// the database, so the next Recover marks them interrupted and replays
// their rounds once, as after a crash. Handle starts nothing afterwards.
func (s *Scheduler) Close() {
	s.mu.Lock()
	s.closed = true
	s.mu.Unlock()
	s.cancel()
	s.wg.Wait()
}

// StopIntake is the first step of stopping the background (design「macOS
// 分发及启动」: stop 先停止接单): from now on no run starts. Handle still
// records what arrives, so a new round's run stays pending, and so do a
// Kiro continuation and a promoted queued round; the next start's Recover
// starts them. Runs already executing go on until Close. It returns at
// once.
func (s *Scheduler) StopIntake() {
	s.mu.Lock()
	s.stopping = true
	s.mu.Unlock()
}

func (s *Scheduler) isClosed() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.closed
}

// Run checks due approvals and round limits every TickInterval and purges
// old audit rows daily (Daily), until ctx is done.
func (s *Scheduler) Run(ctx context.Context) error {
	t := time.NewTicker(s.cfg.TickInterval)
	defer t.Stop()
	s.Daily(ctx)
	last := s.now()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
			s.Tick(ctx)
			if s.now().Sub(last) >= 24*time.Hour {
				s.Daily(ctx)
				last = s.now()
			}
		}
	}
}

// Tick is one timer pass: approvals waiting an hour get their one
// reminder (approvals never expire), rounds over 30 minutes without
// output or 6 hours in total end as timed_out (R5.3), and any pending run
// nobody started is started.
func (s *Scheduler) Tick(ctx context.Context) {
	s.remind(ctx)
	over, err := s.store.TimedOutRounds(ctx)
	if err != nil {
		s.logf("scheduler: timed out rounds: %v", err)
	}
	for _, r := range over {
		s.timeOut(ctx, r)
	}
	s.startPending(ctx)
}

// Daily deletes audit rows older than 90 days, what AgentRelay keeps for
// tasks idle for 7 days (cleanIdle), and staged files whose round never
// started.
func (s *Scheduler) Daily(ctx context.Context) {
	if n, err := s.store.PurgeAudit(ctx); err != nil {
		s.logf("scheduler: purge audit: %v", err)
	} else if n > 0 {
		s.logf("scheduler: purged %d audit rows", n)
	}
	s.cleanIdle(ctx)
	if s.cfg.Attachments != nil {
		if _, err := s.cfg.Attachments.CleanupStaging(s.now()); err != nil {
			s.logf("scheduler: staging cleanup: %v", err)
		}
	}
}

// ResumeLine puts a paused line back to active (the setup page passed the
// failed check again, or the dependency came back) and starts the queued
// rounds it promotes.
func (s *Scheduler) ResumeLine(ctx context.Context, profileID int64) (bool, error) {
	r, err := s.store.ResumeLine(ctx, profileID)
	if err != nil {
		return false, err
	}
	for _, id := range r.Runs {
		s.startRun(id)
	}
	return r.Changed, nil
}

func (s *Scheduler) startPending(ctx context.Context) {
	pending, err := s.store.PendingRuns(ctx)
	if err != nil {
		s.logf("scheduler: pending runs: %v", err)
		return
	}
	for _, p := range pending {
		s.startRun(p.RunID)
	}
}

func (s *Scheduler) notify(ctx context.Context, n Intent) {
	s.cfg.Notifier.Notify(ctx, n)
}

func (s *Scheduler) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

func (s *Scheduler) chat(ctx context.Context, bindingID int64) (Chat, error) {
	c, err := s.store.Chat(ctx, bindingID)
	if err != nil {
		return Chat{}, fmt.Errorf("scheduler: chat of binding %d: %w", bindingID, err)
	}
	return Chat{BindingID: bindingID, Channel: im.ID(c.Channel), ChatID: c.ChatID}, nil
}

// lockApprovals takes the approval lock of a round; call the result to
// release it.
func (s *Scheduler) lockApprovals(roundID int64) func() {
	s.mu.Lock()
	if s.approvalLocks == nil {
		s.approvalLocks = map[int64]*sync.Mutex{}
	}
	m := s.approvalLocks[roundID]
	if m == nil {
		m = &sync.Mutex{}
		s.approvalLocks[roundID] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// lockTask serialises finishing a run with a stop or timeout of the same
// task, so a stop either reaches the run or finds its round ended.
func (s *Scheduler) lockTask(id int64) func() {
	s.mu.Lock()
	m := s.tasks[id]
	if m == nil {
		m = &sync.Mutex{}
		s.tasks[id] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// lockInbox serialises preparing a task's run with the daily cleanup
// removing its inbox: a round accepted after the cleanup looked at the
// task waits, then makes the inbox again.
func (s *Scheduler) lockInbox(id int64) func() {
	s.mu.Lock()
	m := s.inboxes[id]
	if m == nil {
		m = &sync.Mutex{}
		s.inboxes[id] = m
	}
	s.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// roundMem is what the cards of an active round show besides the database.
type roundMem struct {
	cardID  int64
	replyTo string
	steps   []string
	stepsN  int // all the steps the round took; steps keeps the last few
	model   string
	effort  string
	route   string // why that model (自动选的原因, 你指定的)
	full    bool   // the latest run had the owner's 完全权限
	waiting string
	notes   []string
	reply   string // the latest run's reply: the default PR body of a Kiro push
	// earlier are the replies of the round's Kiro runs that ended waiting
	// for the owner: kiro-cli goes on after the hook holds an action and
	// often finishes the task without it, so its answer is there, not in
	// the continuation's reply.
	earlier []string
}

func (s *Scheduler) round(id int64) *roundMem {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.rounds[id]
	if m == nil {
		m = &roundMem{}
		s.rounds[id] = m
	}
	return m
}

func (s *Scheduler) editRound(id int64, fn func(m *roundMem)) roundMem {
	m := s.round(id)
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(m)
	c := *m
	c.steps = append([]string(nil), m.steps...)
	c.notes = append([]string(nil), m.notes...)
	return c
}

// RoundSteps are the steps of a round going on (the last few, newest
// last) and how many it took, as its card shows them (最近步骤); nil when
// the round is not running in this process.
func (s *Scheduler) RoundSteps(id int64) ([]string, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.rounds[id]
	if m == nil {
		return nil, 0
	}
	return append([]string(nil), m.steps...), m.stepsN
}

func (s *Scheduler) forgetRound(id int64) {
	s.mu.Lock()
	delete(s.rounds, id)
	delete(s.approvalLocks, id)
	s.mu.Unlock()
}

func addNote(notes []string, n string) []string {
	for _, have := range notes {
		if have == n {
			return notes
		}
	}
	return append(notes, n)
}

// netProxy is the system proxy for a run starting now (none without
// Config.Proxy).
func (s *Scheduler) netProxy(ctx context.Context) netproxy.Settings {
	if s.cfg.Proxy == nil {
		return netproxy.Settings{}
	}
	return s.cfg.Proxy(ctx)
}

// remind sends 「#n 还在等你确认」 once for each approval waiting
// task.ReminderAfter, as a reply to its approval card.
func (s *Scheduler) remind(ctx context.Context) {
	due, err := s.store.DueReminders(ctx)
	if err != nil {
		s.logf("scheduler: due reminders: %v", err)
		return
	}
	for _, r := range due {
		chat, err := s.chat(ctx, r.BindingID)
		if err != nil {
			s.logf("scheduler: reminder of approval %d: %v", r.ApprovalID, err)
			continue
		}
		s.notify(ctx, Reply{Chat: chat, ReplyTo: r.CardPlatformID, Kind: ReplyApprovalReminder, Number: r.Number, Text: r.Summary})
	}
}
