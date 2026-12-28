// Package ops sends the background's run-state notices to the
// notification chat (design「接单开关和运行状态通知」, R10.2–R10.4, R4.3):
// the heartbeat (an offline gap is kept for the next task card), the dependency check every 10
// minutes that pauses the affected lines with dependency_missing and
// resumes them when the dependencies are back, and the optional daily
// status. The intake switch is internal/task and the scheduler's (tasks 2,
// 11). Every time comes from the injected clock; ops_state keeps what has
// to survive a restart.
package ops

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/kirousage"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Default periods (design: every minute, every 10 minutes).
const (
	DefaultHeartbeat = time.Minute
	DefaultCheck     = 10 * time.Minute
)

// offlineAfter is the heartbeat gap that counts as an interruption
// (R10.2: more than 5 minutes).
const offlineAfter = 5 * time.Minute

// dailyHour: the daily status goes out with the first check from 9:00.
const dailyHour = 9

// Settings are the setup page settings ops reads.
type Settings struct {
	NotifyBinding int64 // the notification chat's binding; 0: none yet
	DailyStatus   bool  // R10.4, off by default
	// DailyHour is the hour from which the daily status goes out; 0 is
	// dailyHour.
	DailyHour int
	// Quiet is the 夜里 setting (ParseQuiet): "" 23-8, "off", "H-H".
	Quiet string
}

// Lines resumes a paused line and starts the rounds that queued meanwhile
// (*scheduler.Scheduler).
type Lines interface {
	ResumeLine(ctx context.Context, profileID int64) (bool, error)
}

var _ Lines = (*scheduler.Scheduler)(nil)

// Config wires Ops. DB, Store, Lines and Notifier are required.
type Config struct {
	DB       *sql.DB
	Store    *task.Store
	Lines    Lines
	Notifier scheduler.Notifier
	// Settings returns the current setup settings; nil means no
	// notification chat and no daily status.
	Settings func() Settings
	// Probe checks the dependencies; nil is a Prober with its defaults.
	Probe Probe
	// Usage is the Kiro account's credits for the daily status
	// (kirousage.Cache.Get); nil leaves the line out.
	Usage func() (*kirousage.Usage, error)
	// Facts are the status lines beyond the database (kiro-bridge's
	// status card): the proxy, the model, Kiro IDE, the power. Nil leaves
	// them out.
	Facts func(ctx context.Context) Facts
	// Requeued is scheduler.Recovery.Requeued of this start: the rounds
	// the restart put back in the queue, for the 已上线 card.
	Requeued int
	// Now is the clock (nil: time.Now); Location is where 9:00 is (nil:
	// time.Local).
	Now      func() time.Time
	Location *time.Location
	// HeartbeatEvery and CheckEvery are the periods of Run; 0 is the
	// default.
	HeartbeatEvery, CheckEvery time.Duration
	// ProxyState tells whether the proxy Kiro goes through is down
	// (netproxy.Watch); nil leaves the proxy alone. ProxyFallback is the
	// owner's stand-in model ("" 不换), FallbackModels the models that work
	// without the proxy, and ProxyAlertAfter how long it must be down
	// before the owner hears of it (0: DefaultProxyAlertAfter).
	ProxyState      func(ctx context.Context) netproxy.State
	ProxyFallback   func() string
	FallbackModels  func(ctx context.Context) []string
	ProxyAlertAfter time.Duration
	// Logf gets diagnostics.
	Logf func(format string, args ...any)
}

// Facts are what the status lines say about this Mac.
type Facts struct {
	// Proxy is the system proxy (host:port) the AI assistants use, ""
	// when none is set.
	Proxy string
	// Model is what Kiro runs on: a model ID, "" for kiro-cli's default;
	// AutoModel when 自动选模型 is on.
	Model     string
	AutoModel bool
	// IDE says whether Kiro IDE runs; nil when unknown.
	IDE *bool
	// Power is the power source in words (doctor), "" when unknown.
	Power string
	// WorkSites is the work sites' logins in words (wt.StatusLine), ""
	// when 工作站点 is off.
	WorkSites string
	// Models are the owner's custom models (「你加的模型」), each as
	// 「名字 · 状态」, for example 「DeepSeek 主力 · 余额 ¥110.00」 (第 6 版 05).
	Models []string
}

// Ops is safe for concurrent use; Run drives it.
type Ops struct {
	cfg     Config
	db      *sql.DB
	store   *task.Store
	now     func() time.Time
	loc     *time.Location
	mu      sync.Mutex
	started bool // the first heartbeat of this start is done
	// The proxy: down since, its address, and whether 代理断了 went out.
	proxyDownSince time.Time
	proxyVia       string
	proxyAlerted   bool
}

// New checks cfg and returns an Ops.
func New(cfg Config) (*Ops, error) {
	if cfg.DB == nil || cfg.Store == nil || cfg.Lines == nil || cfg.Notifier == nil {
		return nil, errors.New("ops: DB, Store, Lines and Notifier are required")
	}
	if cfg.Settings == nil {
		cfg.Settings = func() Settings { return Settings{} }
	}
	if cfg.Probe == nil {
		cfg.Probe = Prober{}
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	if cfg.HeartbeatEvery <= 0 {
		cfg.HeartbeatEvery = DefaultHeartbeat
	}
	if cfg.CheckEvery <= 0 {
		cfg.CheckEvery = DefaultCheck
	}
	if cfg.ProxyAlertAfter <= 0 {
		cfg.ProxyAlertAfter = DefaultProxyAlertAfter
	}
	return &Ops{cfg: cfg, db: cfg.DB, store: cfg.Store, now: cfg.Now, loc: cfg.Location}, nil
}

// Run is app.Ops: a heartbeat and a check at once, then every
// HeartbeatEvery and CheckEvery until ctx ends.
func (o *Ops) Run(ctx context.Context) error {
	go o.KeepAwake(ctx)
	o.logErr("heartbeat", o.Beat(ctx))
	o.logErr("check", o.Check(ctx))
	hb := time.NewTicker(o.cfg.HeartbeatEvery)
	defer hb.Stop()
	ck := time.NewTicker(o.cfg.CheckEvery)
	defer ck.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-hb.C:
			o.logErr("heartbeat", o.Beat(ctx))
		case <-ck.C:
			o.logErr("check", o.Check(ctx))
		}
	}
}

func (o *Ops) logErr(what string, err error) {
	if err != nil && o.cfg.Logf != nil {
		o.cfg.Logf("ops: %s: %v", what, err)
	}
}

func (o *Ops) logf(format string, args ...any) {
	if o.cfg.Logf != nil {
		o.cfg.Logf(format, args...)
	}
}

// Beat writes ops_state.heartbeat_at. When the last one is more than 5
// minutes old (the background stopped, or the Mac slept), the gap goes
// into ops_state.offline_from/offline_to instead of a card of its own: the
// next task card the owner's message starts says it once (the owner,
// 2026-12-16: 「不用提醒，在发任务的时候，提醒离线就好了」). A later gap
// replaces one not told yet.
func (o *Ops) Beat(ctx context.Context) error {
	o.mu.Lock()
	first := !o.started
	o.started = true
	o.mu.Unlock()
	now := o.now()
	var last sql.NullInt64
	err := o.inTx(ctx, func(tx *sql.Tx) error {
		if err := tx.QueryRowContext(ctx, `SELECT heartbeat_at FROM ops_state WHERE id=1`).Scan(&last); err != nil {
			return err
		}
		if last.Valid && now.Sub(time.UnixMilli(last.Int64)) > offlineAfter {
			if _, err := tx.ExecContext(ctx, `UPDATE ops_state SET offline_from=?, offline_to=? WHERE id=1`, last.Int64, now.UnixMilli()); err != nil {
				return err
			}
		}
		_, err := tx.ExecContext(ctx, `UPDATE ops_state SET heartbeat_at=? WHERE id=1`, now.UnixMilli())
		return err
	})
	if err != nil {
		return err
	}
	if first { // every start says so (kiro-bridge 已上线)
		text := "AgentRelay 已在这台 Mac 上线。发 /status 看现在的状态。"
		if n := o.cfg.Requeued; n > 0 {
			text += fmt.Sprintf("\n后台停之前没做完的 %d 个任务已重新排队，接着做。", n)
		}
		o.send(ctx, scheduler.NoticeStarted, o.withStatus(ctx, now, text))
	}
	if !last.Valid || now.Sub(time.UnixMilli(last.Int64)) <= offlineAfter {
		o.proxyBeat(ctx, now)
		return nil
	}
	// Back from sleep or a stop: the proxy's time starts over (kiro-bridge
	// does not tell of the proxy while offline).
	o.mu.Lock()
	if !o.proxyAlerted {
		o.proxyDownSince = time.Time{}
	}
	o.mu.Unlock()
	return nil
}

// Duration says d in minutes, hours and days.
func Duration(d time.Duration) string {
	m := int(d.Round(time.Minute) / time.Minute)
	switch {
	case m < 60:
		return fmt.Sprintf("%d 分钟", m)
	case m < 24*60:
		if m%60 == 0 {
			return fmt.Sprintf("%d 小时", m/60)
		}
		return fmt.Sprintf("%d 小时 %d 分钟", m/60, m%60)
	}
	days, hours := m/(24*60), m%(24*60)/60
	if hours == 0 {
		return fmt.Sprintf("%d 天", days)
	}
	return fmt.Sprintf("%d 天 %d 小时", days, hours)
}

// line is an effective line with its executor's CLI.
type line struct {
	id          int64
	channel     string
	executor    task.Executor
	cliPath     string
	homeDir     string
	state       string
	pauseReason string
}

func (l line) name() string {
	return channelNames[l.channel] + " → " + executorNames[l.executor]
}

var (
	channelNames  = map[string]string{"lark": "Lark", "dingtalk": "钉钉"}
	executorNames = map[task.Executor]string{task.Kiro: "Kiro", task.Codex: "Codex", task.Claude: "Claude Code"}
	lineStates    = map[string]string{"active": "可以接单", "paused": "已暂停", "draft": "配置中",
		"waiting_for_owner": "等你确认绑定", "verifying": "验通中"}
	pauseReasons = map[string]string{
		task.PauseLoginExpired: "执行器登录过期", task.PauseVersionUnverified: "执行器版本太旧",
		task.PauseGuardSelfcheckFailed: "钩子自检没通过", task.PauseConfigCheckFailed: "配置检查没通过",
		task.PauseDependencyMissing: "依赖缺失",
	}
	// itemNames name the missing_key items for the owner.
	itemNames = map[string]string{"kiro": "kiro-cli", "codex": "codex", "claude": "claude", "git": "git"}
)

func (o *Ops) lines(ctx context.Context) ([]line, error) {
	rows, err := o.db.QueryContext(ctx, `SELECT p.id, b.channel, e.executor, e.cli_path, e.home_dir, p.line_state, COALESCE(p.pause_reason, '')
		FROM setup_profile p JOIN binding b ON b.id = p.binding_id JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.effective=1 ORDER BY b.channel, p.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []line
	for rows.Next() {
		var l line
		var exec string
		if err := rows.Scan(&l.id, &l.channel, &exec, &l.cliPath, &l.homeDir, &l.state, &l.pauseReason); err != nil {
			return nil, err
		}
		l.executor = task.Executor(exec)
		out = append(out, l)
	}
	return out, rows.Err()
}

// problems runs the probes: each effective line's executor CLI and, when
// a git workspace is added, git. The keys are the missing_key items.
func (o *Ops) problems(ctx context.Context, lines []line) (map[string]string, error) {
	out := map[string]string{}
	seen := map[string]bool{}
	for _, l := range lines {
		k := string(l.executor) + "\x00" + l.cliPath + "\x00" + l.homeDir
		if seen[k] {
			continue
		}
		seen[k] = true
		if why := o.cfg.Probe.Executor(ctx, l.executor, l.cliPath, l.homeDir); why != "" {
			if prev := out[string(l.executor)]; prev == "" {
				out[string(l.executor)] = why
			}
		}
	}
	var git bool
	if err := o.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM workspace_root r JOIN workspace w ON w.id = r.workspace_id
		WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND r.kind='git')`).Scan(&git); err != nil {
		return nil, err
	}
	if git {
		if why := o.cfg.Probe.Git(ctx); why != "" {
			out["git"] = why
		}
	}
	return out, nil
}

// affected reports whether line l needs a missing dependency: its own
// executor, or git (any line can run a task in a git workspace).
func affected(l line, problems map[string]string) bool {
	return problems[string(l.executor)] != "" || problems["git"] != ""
}

// Key is ops_state.missing_key: the missing items, sorted, joined by ",".
func Key(problems map[string]string) string {
	items := make([]string, 0, len(problems))
	for k := range problems {
		items = append(items, k)
	}
	sort.Strings(items)
	return strings.Join(items, ",")
}

// Check is one dependency check (R10.3), then the daily status (R10.4).
// Lines that need a missing dependency are paused with dependency_missing
// (R4.3); lines paused for that reason whose dependencies are all there
// again are resumed, with their queued rounds. The owner hears of a
// combination of missing items once, when it changes (ops_state.missing_
// key), and once more when nothing is missing any longer.
func (o *Ops) Check(ctx context.Context) error {
	lines, err := o.lines(ctx)
	if err != nil {
		return err
	}
	problems, err := o.problems(ctx, lines)
	if err != nil {
		return err
	}
	var paused, resumed []line
	for i, l := range lines {
		hit := affected(l, problems)
		switch {
		case hit && l.state == task.LineActive:
			changed, err := o.store.PauseLine(ctx, l.id, task.PauseDependencyMissing)
			if err != nil {
				return err
			}
			if changed {
				lines[i].state, lines[i].pauseReason = task.LinePaused, task.PauseDependencyMissing
				paused = append(paused, lines[i])
			}
		case !hit && l.state == task.LinePaused && l.pauseReason == task.PauseDependencyMissing:
			changed, err := o.cfg.Lines.ResumeLine(ctx, l.id)
			if err != nil {
				return err
			}
			if changed {
				lines[i].state, lines[i].pauseReason = task.LineActive, ""
				resumed = append(resumed, lines[i])
			}
		}
	}
	if err := o.alert(ctx, lines, problems, resumed); err != nil {
		return err
	}
	if len(paused) > 0 || len(resumed) > 0 {
		o.logf("ops: dependency check paused %d and resumed %d lines", len(paused), len(resumed))
	}
	o.logErr("morning", o.morning(ctx))
	o.logErr("quota", o.quota(ctx))
	return o.daily(ctx, lines, problems)
}

// alert tells the owner about a new combination of missing items. Without
// a notification chat nothing is recorded, so the next check tries again.
func (o *Ops) alert(ctx context.Context, lines []line, problems map[string]string, resumed []line) error {
	key := Key(problems)
	var prev string
	if err := o.db.QueryRowContext(ctx, `SELECT missing_key FROM ops_state WHERE id=1`).Scan(&prev); err != nil {
		return err
	}
	if key == prev {
		return nil
	}
	chat, ok, err := o.chat(ctx)
	if err != nil || !ok {
		return err
	}
	res, err := o.db.ExecContext(ctx, `UPDATE ops_state SET missing_key=?, missing_notified_at=? WHERE id=1 AND missing_key=?`,
		key, o.now().UnixMilli(), prev)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return err // another check got there first
	}
	if key == "" {
		o.notify(ctx, chat, scheduler.NoticeRestored, restoredText(resumed))
		return nil
	}
	o.notify(ctx, chat, scheduler.NoticeMissing, missingText(lines, problems))
	return nil
}

func missingText(lines []line, problems map[string]string) string {
	var b strings.Builder
	b.WriteString("依赖检查：")
	var parts []string
	for _, k := range strings.Split(Key(problems), ",") {
		parts = append(parts, itemNames[k]+" "+problems[k])
	}
	b.WriteString(strings.Join(parts, "；") + "。\n")
	var hit []string
	for _, l := range lines {
		if affected(l, problems) {
			hit = append(hit, l.name())
		}
	}
	if len(hit) > 0 {
		b.WriteString("受影响的线路已暂停接单：" + strings.Join(hit, "、") + "。依赖恢复后会自动恢复。\n")
	}
	b.WriteString("程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过。")
	return b.String()
}

func restoredText(resumed []line) string {
	if len(resumed) == 0 {
		return "依赖已恢复。"
	}
	names := make([]string, 0, len(resumed))
	for _, l := range resumed {
		names = append(names, l.name())
	}
	return "依赖已恢复，这些线路已恢复接单：" + strings.Join(names, "、") + "。"
}

// daily sends the daily status once a day, with the first check from 9:00
// local time; ops_state.daily_sent_on keeps the date across restarts.
func (o *Ops) daily(ctx context.Context, lines []line, problems map[string]string) error {
	if !o.cfg.Settings().DailyStatus {
		return nil
	}
	now := o.now().In(o.loc)
	hour := o.cfg.Settings().DailyHour
	if hour <= 0 {
		hour = dailyHour
	}
	if now.Hour() < hour {
		return nil
	}
	chat, ok, err := o.chat(ctx)
	if err != nil || !ok {
		return err
	}
	today := now.Format("2006-01-02")
	res, err := o.db.ExecContext(ctx, `UPDATE ops_state SET daily_sent_on=? WHERE id=1 AND daily_sent_on<>?`, today, today)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n != 1 {
		return err // sent today already
	}
	text, err := o.dailyText(ctx, now, lines, problems)
	if err != nil {
		return err
	}
	kind := scheduler.NoticeDaily
	if len(problems) > 0 {
		kind = scheduler.NoticeDailyMissing // red while a dependency is missing
	}
	o.notify(ctx, chat, kind, text)
	return nil
}

func (o *Ops) dailyText(ctx context.Context, now time.Time, lines []line, problems map[string]string) (string, error) {
	status, err := o.status(ctx, now, lines)
	if err != nil {
		return "", err
	}
	var intake string
	if err := o.db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&intake); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(status)
	if intake == "paused" {
		b.WriteString("**接单**：已暂停（发 /resume 恢复）\n")
	} else {
		b.WriteString("**接单**：开着\n")
	}
	if len(lines) == 0 {
		b.WriteString("**线路**：还没有配置好的线路\n")
	} else {
		b.WriteString("**线路**：\n")
		for _, l := range lines {
			state := lineStates[l.state]
			if state == "" {
				state = l.state
			}
			if l.pauseReason != "" {
				state += "（" + pauseReasons[l.pauseReason] + "）"
			}
			fmt.Fprintf(&b, "· %s：%s\n", l.name(), state)
		}
	}
	if len(problems) == 0 {
		b.WriteString("**依赖**：都在")
	} else {
		var parts []string
		for _, k := range strings.Split(Key(problems), ",") {
			parts = append(parts, itemNames[k]+" "+problems[k])
		}
		b.WriteString("**依赖**：缺 " + strings.Join(parts, "；"))
	}
	return b.String(), nil
}

// status is the status lines of kiro-bridge's status card, each ending in
// a newline: the proxy, the model, Kiro IDE and the power (Config.Facts),
// the Kiro account's credits, and the past 24 hours: rounds, rounds done,
// Kiro credits.
func (o *Ops) status(ctx context.Context, now time.Time, lines []line) (string, error) {
	since := now.Add(-24 * time.Hour).UnixMilli()
	var rounds, done int
	var credits float64
	if err := o.db.QueryRowContext(ctx, `SELECT COUNT(*), COALESCE(SUM(state='done'), 0) FROM round WHERE created_at >= ?`, since).
		Scan(&rounds, &done); err != nil {
		return "", err
	}
	if err := o.db.QueryRowContext(ctx, `SELECT COALESCE(SUM(x.credits), 0) FROM run x JOIN task t ON t.id = x.task_id
		WHERE t.executor='kiro' AND x.ended_at >= ?`, since).Scan(&credits); err != nil {
		return "", err
	}
	kiro := false
	for _, l := range lines {
		kiro = kiro || l.executor == task.Kiro
	}
	var b strings.Builder
	if o.cfg.Facts != nil {
		f := o.cfg.Facts(ctx)
		switch {
		case f.Proxy != "":
			b.WriteString("**代理**：开着（" + f.Proxy + "）\n")
		case kiro:
			b.WriteString("**代理**：没开（不走代理时，Kiro 可能用不了 Claude 模型）\n")
		default:
			b.WriteString("**代理**：没开\n")
		}
		if kiro {
			switch {
			case f.AutoModel:
				b.WriteString("**模型**：自动选（Haiku / Sonnet / Opus）\n")
			case f.Model != "":
				b.WriteString("**模型**：" + f.Model + "\n")
			default:
				b.WriteString("**模型**：kiro-cli 的默认模型\n")
			}
			if f.IDE != nil {
				if *f.IDE {
					b.WriteString("**Kiro IDE**：开着\n")
				} else {
					b.WriteString("**Kiro IDE**：没开\n")
				}
			}
		}
		for _, m := range f.Models {
			b.WriteString("**你加的模型**：" + m + "\n")
		}
		if f.Power != "" {
			b.WriteString("**电源**：" + f.Power + "\n")
		}
		if f.WorkSites != "" {
			b.WriteString("**工作站点**：" + f.WorkSites + "\n")
		}
	}
	if q := o.quotaLine(lines); q != "" {
		b.WriteString("**Kiro 额度**：" + q + "\n")
	}
	fmt.Fprintf(&b, "**过去 24 小时**：派活 %d 次，做完 %d 次", rounds, done)
	if credits > 0 {
		b.WriteString("，花费 " + credit(credits) + " credits")
	}
	b.WriteString("\n")
	return b.String(), nil
}

// withStatus is text, a blank line and the status lines (the daily and 已上
// 线, as kiro-bridge's); text alone when they cannot be read.
func (o *Ops) withStatus(ctx context.Context, now time.Time, text string) string {
	lines, err := o.lines(ctx)
	if err != nil {
		o.logf("ops: lines: %v", err)
		return text
	}
	st, err := o.status(ctx, now, lines)
	if err != nil {
		o.logf("ops: status: %v", err)
		return text
	}
	return text + "\n\n" + strings.TrimSuffix(st, "\n")
}

// quotaLine is the month's Kiro credits for the status lines (the same
// figure as the console's, written as kiro-bridge did: 已用 842.1 / 10000
// （8%）), "" without a Kiro line or a Usage.
func (o *Ops) quotaLine(lines []line) string {
	kiro := false
	for _, l := range lines {
		kiro = kiro || l.executor == task.Kiro
	}
	if o.cfg.Usage == nil || !kiro {
		return ""
	}
	u, err := o.cfg.Usage()
	switch {
	case u != nil:
		return u.Text()
	case err != nil:
		return "查不到"
	}
	return "" // the first read has not ended yet (right after a start)
}

func credit(c float64) string {
	s := fmt.Sprintf("%.2f", c)
	s = strings.TrimRight(strings.TrimRight(s, "0"), ".")
	if s == "" || s == "-0" {
		return "0"
	}
	return s
}

// chat is the notification chat; ok is false when there is none.
func (o *Ops) chat(ctx context.Context) (scheduler.Chat, bool, error) {
	id := o.cfg.Settings().NotifyBinding
	if id == 0 {
		return scheduler.Chat{}, false, nil
	}
	c, err := o.store.Chat(ctx, id)
	if errors.Is(err, task.ErrNotFound) || err == nil && c.ChatID == "" {
		return scheduler.Chat{}, false, nil
	}
	if err != nil {
		return scheduler.Chat{}, false, err
	}
	return scheduler.Chat{BindingID: id, Channel: im.ID(c.Channel), ChatID: c.ChatID}, true, nil
}

// Notice posts text, a notice of kind (scheduler.Notice*), in the
// notification chat; false when there is none (the console's test message
// and setting changes).
func (o *Ops) Notice(ctx context.Context, kind, text string) bool {
	chat, ok, err := o.chat(ctx)
	if err != nil {
		o.logf("ops: notification chat: %v", err)
	}
	if ok && !o.hold(ctx, kind, text) {
		o.notify(ctx, chat, kind, text)
	}
	return ok
}

// Ask posts a notice of kind with answer buttons for id in the
// notification chat (a work site write from this Mac); false: there is no
// notification chat.
func (o *Ops) Ask(ctx context.Context, kind, text string, id int64) bool {
	chat, ok, err := o.chat(ctx)
	if err != nil {
		o.logf("ops: notification chat: %v", err)
	}
	if ok {
		o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: kind, Text: text, Number: id})
	}
	return ok
}

// Titled posts a notice of kind with its own title (an AI team result
// card: number is the collaboration task, count its scheduler.Team* bits)
// in the notification chat; text is the notice for a chat without
// buttons, buttonText the card's body with its buttons. false: there is
// no notification chat.
func (o *Ops) Titled(ctx context.Context, kind, title, text, buttonText string, number int64, count int) bool {
	chat, ok, err := o.chat(ctx)
	if err != nil {
		o.logf("ops: notification chat: %v", err)
	}
	if ok {
		o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: kind, Reason: title, Text: text, ButtonText: buttonText,
			Number: number, Count: count})
	}
	return ok
}

// Choices posts a Titled notice with a button per choice (团队管家's asks
// and recommendations); false: there is no notification chat.
func (o *Ops) Choices(ctx context.Context, kind, title, text string, number int64, count int, choices []string) bool {
	chat, ok, err := o.chat(ctx)
	if err != nil {
		o.logf("ops: notification chat: %v", err)
	}
	if ok {
		o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: kind, Reason: title, Text: text,
			Number: number, Count: count, Choices: choices})
	}
	return ok
}

// send posts text, a notice of kind (scheduler.Notice*), in the
// notification chat when there is one.
func (o *Ops) send(ctx context.Context, kind, text string) {
	chat, ok, err := o.chat(ctx)
	if err != nil {
		o.logf("ops: notification chat: %v", err)
	}
	if ok && !o.hold(ctx, kind, text) {
		o.notify(ctx, chat, kind, text)
	}
}

func (o *Ops) notify(ctx context.Context, chat scheduler.Chat, kind, text string) {
	o.cfg.Notifier.Notify(ctx, scheduler.Reply{Chat: chat, Kind: scheduler.ReplyNotice, Word: kind, Text: text})
}

func (o *Ops) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := o.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

// StatusLines are the daily status's facts for /status and the Lark
// menu's 状态 (the owner asks instead of getting them every day): the
// proxy, the model, Kiro IDE, the power, the Kiro account's credits, the
// past 24 hours and the dependencies as the last check found them. Each
// line has its label in **bold**; "" when they cannot be read.
func (o *Ops) StatusLines(ctx context.Context) string {
	lines, err := o.lines(ctx)
	if err != nil {
		o.logf("ops: lines: %v", err)
		return ""
	}
	st, err := o.status(ctx, o.now(), lines)
	if err != nil {
		o.logf("ops: status: %v", err)
		return ""
	}
	var missing string
	if err := o.db.QueryRowContext(ctx, `SELECT missing_key FROM ops_state WHERE id=1`).Scan(&missing); err != nil {
		o.logf("ops: missing key: %v", err)
		return strings.TrimRight(st, "\n")
	}
	if missing == "" {
		return st + "**依赖**：都在"
	}
	var names []string
	for _, k := range strings.Split(missing, ",") {
		if n := itemNames[k]; n != "" {
			names = append(names, n)
		} else {
			names = append(names, k)
		}
	}
	return st + "**依赖**：缺 " + strings.Join(names, "、")
}
