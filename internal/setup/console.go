package setup

import (
	"agentrelay/internal/memory"
	"agentrelay/internal/wt"
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/doctor"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// ConsoleBackend is what the console (控制台) asks of the running
// background: the scheduler's decisions and stops, and the notification
// chat. Nil disables those actions (the console still shows its data).
type ConsoleBackend interface {
	DecideConsole(ctx context.Context, approvalID int64, approve bool) (task.Decided, error)
	StopConsole(ctx context.Context, taskID int64) error
	SetRoundGrant(on bool)
	// Notice posts a notice of kind (scheduler.Notice*) in the
	// notification chat; false when there is none.
	Notice(ctx context.Context, kind, text string) bool
}

// ConsoleDoctor is the health check of the running background, when the
// console backend has one: 「一键体检」 and the overview's model services and
// power.
type ConsoleDoctor interface {
	Doctor(ctx context.Context) []doctor.Finding
	Health(ctx context.Context) []doctor.Finding
}

// DoctorView is the last 「一键体检」: when it ran and what it found.
type DoctorView struct {
	At       int64            `json:"at"` // ms
	Findings []doctor.Finding `json:"findings"`
	Failed   bool             `json:"failed"`
}

// ConsoleView is the data of the console's 概览, 任务 and 权限 that the
// configured view does not carry; GET /api/console.
type ConsoleView struct {
	Counts  ConsoleCounts `json:"counts"`
	Pending []PendingView `json:"pending"`
	Running []RoundView   `json:"running"`
	Recent  []RoundView   `json:"recent"`
	Folders []FolderPerms `json:"folders"`
	Global  GlobalPerms   `json:"global"`
	Perms   []PermInfo    `json:"perms"`
	// Health is the overview's model services and power (nil while the
	// first check runs); Doctor the last 「一键体检」.
	Health []doctor.Finding `json:"health"`
	// WT is the 「工作站点」 page; nil when the background has none.
	WT *wt.View `json:"wt,omitempty"`
	// WTNote is what the last 工作站点 change said (shown once).
	WTNote string      `json:"wt_note,omitempty"`
	Doctor *DoctorView `json:"doctor,omitempty"`
	// Quota is the Kiro account's credits, nil when not asked (no Kiro
	// line); Error set when it could not be read.
	Quota *QuotaView `json:"quota,omitempty"`
	// Version and Program are this AgentRelay's (帮助).
	Version string `json:"version,omitempty"`
	Program string `json:"program,omitempty"`
	// Owner and Computer are the greeting's name and 这台 Mac ("" unknown).
	Owner    string `json:"owner,omitempty"`
	Computer string `json:"computer,omitempty"`
	// Today is the overview's 「今天」.
	Today TodayView `json:"today"`
	// Evo is the top bar's next generation (nil: nothing to say).
	Evo *EvoBar `json:"evo,omitempty"`
	// Shot: 截屏 works here (AgentRelay.app's window process).
	Shot bool `json:"shot"`
}

// EvoBar is the next generation in the top bar: up (可以升级了), trial (试
// 用中, Hours left) or switch (试用满一天，可以全部换).
type EvoBar struct {
	Kind  string `json:"kind"`
	Text  string `json:"text"`
	Hours int    `json:"hours,omitempty"`
}

// TodayView is the overview's 「今天」: rounds that ended today, the
// handoffs the AI teams made (one per dispatch to a member, each with its
// task package) and what AgentRelay answered by itself without a model
// (commands, confirmations, stops).
type TodayView struct {
	Done     int `json:"done"`
	Handoffs int `json:"handoffs"`
	Local    int `json:"local"`
}

// QuotaView is the overview's 「Kiro 额度」.
type QuotaView struct {
	Known bool    `json:"known"`
	Used  float64 `json:"used"`
	Limit float64 `json:"limit"`
	Plan  string  `json:"plan,omitempty"`
	Reset int64   `json:"reset,omitempty"` // ms
	At    int64   `json:"at,omitempty"`    // ms: when it was read
}

// ConsoleCounts are the overview's numbers.
type ConsoleCounts struct {
	Running      int     `json:"running"`
	Queued       int     `json:"queued"`
	Pending      int     `json:"pending"`
	DoneToday    int     `json:"done_today"`
	CreditsToday float64 `json:"credits_today"`
}

// PendingView is an approval waiting for the owner.
type PendingView struct {
	ApprovalID int64  `json:"approval_id"`
	TaskID     int64  `json:"task_id"`
	Number     int64  `json:"number"`
	Title      string `json:"title"`
	Workspace  string `json:"workspace"`
	Summary    string `json:"summary"`
	Rule       string `json:"rule"`
	RuleTitle  string `json:"rule_title"`
	Proxied    bool   `json:"proxied"`
	Since      int64  `json:"since"` // ms: when the approval was sent
}

// RoundView is a round in the console's lists.
type RoundView struct {
	TaskID    int64   `json:"task_id"`
	Number    int64   `json:"number"`
	RoundID   int64   `json:"round_id"`
	Title     string  `json:"title"`
	Workspace string  `json:"workspace"`
	Executor  string  `json:"executor"`
	State     string  `json:"state"`
	Reason    string  `json:"reason,omitempty"`
	Stopping  bool    `json:"stopping,omitempty"` // stopped, the run not ended yet
	Model     string  `json:"model,omitempty"`
	Effort    string  `json:"effort,omitempty"`
	Route     string  `json:"route,omitempty"` // why that model
	At        int64   `json:"at"`              // ms: ended, or started, or created
	Seconds   int64   `json:"seconds"`         // active time
	Credits   float64 `json:"credits"`
}

// FolderPerms are one folder's permissions (控制台「权限」).
type FolderPerms struct {
	RootID    int64           `json:"root_id"`
	Workspace string          `json:"workspace"`
	Executor  string          `json:"executor"`
	Path      string          `json:"path"`
	Kind      string          `json:"kind"`
	Allowed   map[string]bool `json:"allowed"`
}

// GlobalPerms are the settings for every folder.
type GlobalPerms struct {
	RoundGrant bool  `json:"round_grant"`
	DailyHour  int   `json:"daily_hour"`
	DailyHours []int `json:"daily_hours"`
	// Quiet is 夜里 ("" 23-8, "off", "H-H"); QuietChoices what the page
	// offers.
	Quiet        string   `json:"quiet"`
	QuietChoices []string `json:"quiet_choices"`
	Handoff      bool     `json:"handoff"`
	AutoModel    bool     `json:"auto_model"`
	// ModelsAllowed limits 自动选模型 to these model IDs; empty: no limit.
	ModelsAllowed []string `json:"models_allowed,omitempty"`
	FullAccess    bool     `json:"full_access"`
	Strict        bool     `json:"strict"` // 严格模式 (Kiro); off is 「和 IDE 一样」
	// Managed: a company manages this Mac (MDM); 权限 recommends 严格模式.
	Managed bool `json:"managed,omitempty"`
	// Allow are the groups of 「和 IDE 一样」's list turned to 直接做.
	Allow   map[string]bool `json:"allow"`
	MaxRuns int             `json:"max_runs"` // -1: no limit
	// IDELogin is 「复用 Kiro IDE 登录」; IDEPresent whether this Mac has
	// a Kiro IDE login to reuse.
	IDELogin   bool  `json:"ide_login"`
	IDEPresent bool  `json:"ide_present"`
	MaxRunsOf  []int `json:"max_runs_choices"`
	// ProxyFallback is 「代理断了时临时用哪个模型」 ("" 不换).
	ProxyFallback string `json:"proxy_fallback"`
	// ProxyAddr is 「网络代理」 ("" 跟随系统); SystemProxy the system's
	// https proxy right now ("" none), shown next to it.
	ProxyAddr   string `json:"proxy_addr"`
	SystemProxy string `json:"system_proxy"`
}

// PermInfo describes a permission the owner may allow.
type PermInfo struct {
	Key   string `json:"key"`
	Title string `json:"title"`
	Text  string `json:"text"`
}

// permInfos are the four permissions, in the console's order.
var permInfos = []PermInfo{
	{task.PermPush, "推送当前分支、开 PR", "推到 main、master 这类默认分支仍然不做。放开后由 AgentRelay 直接代为推送，不再发确认卡片。"},
	{task.PermDeleteMerged, "删除已经合并的分支和 worktree", "只限已经合进默认分支的本地分支；没合并的、远端的分支和 tag 仍然先问你。"},
	{task.PermDependency, "安装新的依赖包", "例如 npm install 某个包、go get、pip install。按锁文件安装本来就直接做。"},
	{task.PermDiscard, "切换分支、丢掉没提交的改动、改写本地提交", "会影响你在电脑上手头的改动，以及同一个文件夹里的其他任务。"},
}

func permTitle(key string) string {
	for _, p := range permInfos {
		if p.Key == key {
			return p.Title
		}
	}
	return key
}

// recentDays is how far back the console's task list goes.
const recentDays = 30

// Console returns the console's data.
func (s *Service) Console(ctx context.Context) (ConsoleView, error) {
	now := s.now()
	day := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
	v := ConsoleView{Version: s.cfg.Version, Program: s.cfg.Executable}
	c, err := s.tasks.Counts(ctx, day)
	if err != nil {
		return v, err
	}
	v.Counts = ConsoleCounts{Running: c.Running, Queued: c.Queued, Pending: c.Pending, DoneToday: c.DoneToday, CreditsToday: c.CreditsToday}
	v.Today.Done = c.DoneToday
	if v.Today.Local, err = s.tasks.LocalToday(ctx, day); err != nil {
		return v, err
	}
	if err := s.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_run WHERE created_at >= ?", day.UnixMilli()).Scan(&v.Today.Handoffs); err != nil {
		return v, err
	}
	if s.cfg.Who != nil {
		v.Owner, v.Computer = s.cfg.Who()
	}
	pend, err := s.tasks.PendingApprovals(ctx)
	if err != nil {
		return v, err
	}
	for _, p := range pend {
		v.Pending = append(v.Pending, PendingView{ApprovalID: p.ApprovalID, TaskID: p.TaskID, Number: p.Number, Title: p.Title,
			Workspace: p.Workspace, Summary: p.Summary, Rule: p.RuleID, RuleTitle: policy.RuleTitle(p.RuleID), Proxied: p.Proxied,
			Since: p.Since.UnixMilli()})
	}
	active, err := s.tasks.ConsoleRounds(ctx, true, time.Time{}, 0, 50)
	if err != nil {
		return v, err
	}
	v.Running = roundViews(active)
	recent, err := s.tasks.ConsoleRounds(ctx, false, now.AddDate(0, 0, -recentDays), 0, 100)
	if err != nil {
		return v, err
	}
	v.Recent = roundViews(recent)
	perms, err := s.tasks.AllOwnerPerms(ctx)
	if err != nil {
		return v, err
	}
	for _, exec := range Executors {
		ws, err := s.Workspaces(ctx, exec)
		if err != nil {
			return v, err
		}
		for _, w := range ws {
			for _, f := range w.Folders {
				allowed := map[string]bool{}
				for k, on := range perms[f.ID] {
					allowed[k] = on
				}
				v.Folders = append(v.Folders, FolderPerms{RootID: f.ID, Workspace: w.Name, Executor: exec, Path: f.Path,
					Kind: f.Kind, Allowed: allowed})
			}
		}
	}
	s.mu.Lock()
	b, dv := s.cfg.Console, s.doctor
	s.mu.Unlock()
	if d, ok := b.(ConsoleDoctor); ok {
		v.Health = d.Health(ctx)
	}
	if f := s.bridgeConflict(ctx); f != nil {
		v.Health = append([]doctor.Finding{*f}, v.Health...)
	}
	v.Doctor = dv
	if s.cfg.Usage != nil && s.kiroLine(ctx) {
		q := &QuotaView{}
		if u, _ := s.cfg.Usage(); u != nil {
			q = &QuotaView{Known: true, Used: u.Used, Limit: u.Limit, Plan: u.Plan, At: u.At.UnixMilli()}
			if !u.Reset.IsZero() {
				q.Reset = u.Reset.UnixMilli()
			}
		}
		v.Quota = q
	}
	v.Evo = s.evoBar(ctx)
	_, v.Shot = s.cfg.GUI.(Screenshotter)
	st := s.Settings()
	v.Global = GlobalPerms{Managed: managed(), RoundGrant: !st.NoRoundGrant, DailyHour: st.Daily(), DailyHours: DailyHours, Quiet: st.Quiet, QuietChoices: QuietChoices,
		Handoff: !st.NoHandoff, AutoModel: !st.NoAutoModel, ModelsAllowed: st.ModelsAllowed, FullAccess: st.FullAccess, Strict: st.Strict, Allow: allowShown(st), MaxRuns: maxRunsShown(st), MaxRunsOf: MaxRunsChoices,
		IDELogin: st.KiroIDELogin, IDEPresent: s.cfg.IDELogin != nil && s.cfg.IDELogin.Present(), ProxyFallback: st.ProxyFallback,
		ProxyAddr: st.ProxyAddr, SystemProxy: s.systemProxy()}
	v.Perms = permInfos
	if s.cfg.WT != nil {
		w := s.cfg.WT.View(ctx)
		v.WT = &w
		s.mu.Lock()
		v.WTNote, s.wtNote = s.wtNote, ""
		s.mu.Unlock()
	}
	return v, nil
}

// allowTitles name the groups of 「和 IDE 一样」's list the owner may turn
// to 直接做 (policy.LooseGroups).
var allowTitles = map[string]string{
	"push": "推送和合并", "deploy": "部署、改服务器或集群、连服务器", "upload": "上传文件到网上、写数据库",
	"delete": "删除这个文件夹以外的文件、删除分支", "sudo": "用管理员权限（sudo）",
}

func allowShown(st Settings) map[string]bool {
	out := map[string]bool{}
	for g := range allowTitles {
		out[g] = st.Allow[g]
	}
	return out
}

func maxRunsShown(st Settings) int {
	if st.MaxRuns < 0 {
		return -1
	}
	return st.Parallel()
}

// kiroLine reports whether an effective line runs Kiro.
func (s *Service) kiroLine(ctx context.Context) bool {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM setup_profile p JOIN executor_profile e ON e.id = p.executor_profile_id
		WHERE p.effective = 1 AND e.executor = 'kiro'`).Scan(&n)
	return err == nil && n > 0
}

func roundViews(rs []task.ConsoleRound) []RoundView {
	out := make([]RoundView, 0, len(rs))
	for _, r := range rs {
		at := r.EndedAt
		if at.IsZero() {
			at = r.StartedAt
		}
		if at.IsZero() {
			at = r.CreatedAt
		}
		out = append(out, RoundView{TaskID: r.TaskID, Number: r.Number, RoundID: r.RoundID, Title: r.Title, Workspace: r.Workspace,
			Executor: string(r.Executor), State: r.State, Reason: r.Reason, Stopping: r.Stopping, Model: r.Model, Effort: r.Effort, Route: r.Route, At: at.UnixMilli(),
			Seconds: int64(r.Active / time.Second), Credits: r.Credits})
	}
	return out
}

// AuditView is a page of the console's 「记录」.
type AuditView struct {
	Rows []AuditRowView `json:"rows"`
	More bool           `json:"more"`
}

// AuditRowView is one audit record, with its rule's title.
type AuditRowView struct {
	ID         int64  `json:"id"`
	At         int64  `json:"at"` // ms
	Type       string `json:"type"`
	TaskNumber int64  `json:"task_number,omitempty"`
	Workspace  string `json:"workspace,omitempty"`
	Level      string `json:"level,omitempty"`
	Rule       string `json:"rule,omitempty"`
	RuleTitle  string `json:"rule_title,omitempty"`
	Target     string `json:"target,omitempty"`
	// TargetText, TargetCode and TargetNote are the target in words
	// (TargetText).
	TargetText string `json:"target_text,omitempty"`
	TargetCode string `json:"target_code,omitempty"`
	TargetNote string `json:"target_note,omitempty"`
	Decision   string `json:"decision,omitempty"`
	Source     string `json:"source,omitempty"`
}

const auditPage = 100

// Audit returns a page of audit records for the console.
func (s *Service) Audit(ctx context.Context, filter string, before int64) (AuditView, error) {
	rows, err := s.tasks.AuditRows(ctx, filter, before, auditPage+1)
	if err != nil {
		return AuditView{}, err
	}
	v := AuditView{Rows: []AuditRowView{}}
	if len(rows) > auditPage {
		rows, v.More = rows[:auditPage], true
	}
	for _, r := range rows {
		title := ""
		if r.RuleID != "" {
			title = policy.RuleTitle(r.RuleID)
		}
		row := AuditRowView{ID: r.ID, At: r.At.UnixMilli(), Type: r.Type, TaskNumber: r.TaskNumber,
			Workspace: r.Workspace, Level: r.Level, Rule: r.RuleID, RuleTitle: title, Target: r.Target, Decision: r.Decision,
			Source: r.DecisionSource}
		switch r.Type {
		case "action_judged":
			row.TargetText, row.TargetCode, row.TargetNote = TargetText(r.Target)
		case task.AuditTaskCreated: // the target is the folder's kind
			row.TargetText = "新任务"
			row.TargetNote = map[string]string{task.KindGit: "git 仓库", task.KindPlain: "普通文件夹"}[r.Target]
		case "approval_requested": // 「<rule title>（<target>）」, the title is in its own column
			if _, in, ok := strings.Cut(r.Target, "（"); ok && strings.HasSuffix(in, "）") {
				row.TargetText, row.TargetCode, row.TargetNote = TargetText(strings.TrimSuffix(in, "）"))
			}
		}
		v.Rows = append(v.Rows, row)
	}
	return v, nil
}

// WriteAuditCSV writes up to 90 days of audit records as CSV.
func (s *Service) WriteAuditCSV(ctx context.Context, w io.Writer, filter string) error {
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"时间", "事件", "任务", "工作区", "级别", "规则", "目标", "决定", "来源"}); err != nil {
		return err
	}
	var before int64
	for {
		rows, err := s.tasks.AuditRows(ctx, filter, before, 1000)
		if err != nil {
			return err
		}
		for _, r := range rows {
			num := ""
			if r.TaskNumber != 0 {
				num = "#" + strconv.FormatInt(r.TaskNumber, 10)
			}
			if err := cw.Write([]string{r.At.In(s.loc()).Format("2006-01-02 15:04:05"), r.Type, num, r.Workspace, r.Level,
				r.RuleID, r.Target, r.Decision, r.DecisionSource}); err != nil {
				return err
			}
		}
		if len(rows) < 1000 {
			break
		}
		before = rows[len(rows)-1].ID
	}
	cw.Flush()
	return cw.Error()
}

func (s *Service) loc() *time.Location { return s.now().Location() }

// consoleAction runs a console action (/api/action).
func (s *Service) consoleAction(ctx context.Context, a ActionRequest) error {
	id := func(name string) (int64, error) {
		n, err := strconv.ParseInt(a.Args[name], 10, 64)
		if err != nil || n <= 0 {
			return 0, ErrWorkspace{"没有这一项"}
		}
		return n, nil
	}
	switch a.Action {
	case "approve":
		if s.cfg.Console == nil {
			return ErrWorkspace{"后台还没准备好，过一会儿再试"}
		}
		n, err := id("approval_id")
		if err != nil {
			return err
		}
		d, err := s.cfg.Console.DecideConsole(ctx, n, a.Args["decision"] == "approved")
		switch {
		case err != nil && errors.Is(err, task.ErrNotFound):
			return ErrWorkspace{"没有这个确认"}
		case err != nil:
			return err
		case !d.Applied:
			return ErrWorkspace{"这个确认已经处理过了：" + decidedText(d)}
		}
		return nil
	case "stop_task":
		if s.cfg.Console == nil {
			return ErrWorkspace{"后台还没准备好，过一会儿再试"}
		}
		n, err := id("task_id")
		if err != nil {
			return err
		}
		err = s.cfg.Console.StopConsole(ctx, n)
		if errors.Is(err, task.ErrNothingToStop) {
			return ErrWorkspace{"这个任务已经停了"}
		}
		return err
	case "perm":
		n, err := id("root_id")
		if err != nil {
			return err
		}
		return s.setPerm(ctx, n, a.Args["key"], a.Args["allowed"] == "1")
	case "console_setting":
		return s.consoleSetting(ctx, a.Args["key"], a.Args["value"])
	case "wt":
		if s.cfg.WT == nil {
			return ErrWorkspace{"这个版本没有「工作站点」"}
		}
		msg, err := s.cfg.WT.Action(ctx, a.Args)
		if text, ok := wt.IsInvalid(err); ok {
			return ErrWorkspace{text}
		}
		if err != nil {
			return err
		}
		if op := a.Args["op"]; op == "enable" || op == "replace_skill" || op == "allow_host" || strings.HasPrefix(op, "save_") || strings.HasPrefix(op, "delete_") {
			if err := s.tasks.AuditSetting(ctx, "wt_"+a.Args["op"], "工作站点", wtShown(a.Args)); err != nil {
				s.logf("audit setting: %v", err)
			}
		}
		s.mu.Lock()
		s.wtNote = msg
		s.mu.Unlock()
		return nil
	case "doctor":
		s.mu.Lock()
		b := s.cfg.Console
		s.mu.Unlock()
		d, ok := b.(ConsoleDoctor)
		if !ok {
			return ErrWorkspace{"后台还没准备好，过一会儿再试"}
		}
		fs := d.Doctor(ctx)
		s.mu.Lock()
		s.doctor = &DoctorView{At: s.nowMs(), Findings: fs, Failed: doctor.Failed(fs)}
		s.mu.Unlock()
		return nil
	case "stop_bridge": // 「帮我停掉旧桥接」 on the overview's health
		if err := StopOldBridge(ctx, s.cfg.Home); err != nil {
			return ErrWorkspace{"没能停掉旧桥接：" + err.Error() + "。在终端里运行页面上写的命令停掉它"}
		}
		s.bridge.mu.Lock()
		s.bridge.at = time.Time{}
		s.bridge.mu.Unlock()
		return nil
	case "health_recheck": // the overview's 「再查一次」
		s.mu.Lock()
		b := s.cfg.Console
		s.mu.Unlock()
		if d, ok := b.(interface{ RecheckHealth(context.Context) }); ok {
			d.RecheckHealth(ctx)
		}
		return nil
	case "test_notify":
		if s.cfg.Console == nil || !s.cfg.Console.Notice(ctx, "test", "这是从电脑上的 AgentRelay 控制台发的测试消息。收到了就说明通知能发到这里。") {
			return ErrWorkspace{"还没有可以发通知的私聊"}
		}
		return nil
	}
	return ErrWorkspace{"不认识的操作"}
}

func decidedText(d task.Decided) string {
	switch {
	case d.State == task.Approved:
		return "已同意"
	case d.State == task.Declined:
		return "已不同意"
	case d.Source == task.SourceTimeout:
		return "没回，按不同意处理了"
	}
	return "已失效"
}

// setPerm changes one folder's permission, audits it and tells the owner
// in the notification chat (R6.5: someone else changing it would show).
func (s *Service) setPerm(ctx context.Context, rootID int64, key string, allowed bool) error {
	var folder, name string
	for _, exec := range Executors {
		ws, err := s.Workspaces(ctx, exec)
		if err != nil {
			return err
		}
		for _, w := range ws {
			for _, f := range w.Folders {
				if f.ID == rootID {
					folder, name = f.Path, w.Name
					if len(w.Folders) > 1 {
						name += " / " + filepath.Base(f.Path)
					}
				}
			}
		}
	}
	if folder == "" {
		return ErrWorkspace{"没有这个文件夹"}
	}
	if (key == task.PermPush || key == task.PermDeleteMerged || key == task.PermDiscard) && allowed {
		for _, exec := range Executors {
			ws, _ := s.Workspaces(ctx, exec)
			for _, w := range ws {
				for _, f := range w.Folders {
					if f.ID == rootID && f.Kind != KindGit {
						return ErrWorkspace{"普通文件夹没有分支和推送，这一项不用放开"}
					}
				}
			}
		}
	}
	changed, err := s.tasks.SetOwnerPerm(ctx, rootID, key, allowed, name+" · "+permTitle(key))
	if err != nil {
		if errors.Is(err, task.ErrNotFound) {
			return ErrWorkspace{"没有这个文件夹"}
		}
		return ErrWorkspace{"没有这一项"}
	}
	if changed && s.cfg.Console != nil {
		text := fmt.Sprintf("你在电脑上的控制台里放开了「%s」的「%s」：AI 做这件事时不再问你，直接做。", name, permTitle(key))
		if !allowed {
			text = fmt.Sprintf("你在电脑上的控制台里把「%s」的「%s」改回了先问你。", name, permTitle(key))
		}
		s.cfg.Console.Notice(ctx, "setting", text)
	}
	return nil
}

// consoleSetting changes a setting for every folder (控制台「权限」所有文件夹
// 通用), audits it, applies it to the running background and tells the
// owner.
func (s *Service) consoleSetting(ctx context.Context, key, value string) error {
	if key == "appearance" {
		// Only how the console looks: no audit record, no notice.
		if value != "system" && value != "light" && value != "dark" {
			return ErrWorkspace{"没有这个选项"}
		}
		if value == "system" {
			value = ""
		}
		return s.state.update(func(p *persisted) { p.Settings.Appearance = value })
	}
	var target, shown string
	switch key {
	case "round_grant":
		on := value == "1"
		if err := s.state.update(func(p *persisted) { p.Settings.NoRoundGrant = !on }); err != nil {
			return err
		}
		if s.cfg.Console != nil {
			s.cfg.Console.SetRoundGrant(on)
		}
		target, shown = "同意一次后这一轮里别的也直接做", map[bool]string{true: "开", false: "关"}[on]
	case "handoff":
		on := value == "1"
		if err := s.state.update(func(p *persisted) { p.Settings.NoHandoff = !on }); err != nil {
			return err
		}
		target, shown = "上下文太长时自动换新会话", map[bool]string{true: "开", false: "关"}[on]
	case "auto_memory":
		on := value == "1"
		if on && s.Settings().NoAutoMemory {
			// What was said while it was off stays unread.
			if err := memory.SkipAll(ctx, s.db); err != nil {
				return err
			}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.NoAutoMemory = !on }); err != nil {
			return err
		}
		target, shown = "从对话里自动记", map[bool]string{true: "开", false: "关"}[on]
	case "full_access":
		on := value == "1"
		if err := s.state.update(func(p *persisted) { p.Settings.FullAccess = on }); err != nil {
			return err
		}
		target, shown = "完全权限（Kiro）", map[bool]string{true: "开", false: "关"}[on]
	case "allow_push", "allow_deploy", "allow_upload", "allow_delete", "allow_sudo":
		g, on := strings.TrimPrefix(key, "allow_"), value == "1"
		if err := s.state.update(func(p *persisted) {
			if p.Settings.Allow == nil {
				p.Settings.Allow = map[string]bool{}
			}
			if on {
				p.Settings.Allow[g] = true
			} else {
				delete(p.Settings.Allow, g)
			}
		}); err != nil {
			return err
		}
		target, shown = allowTitles[g]+"（和 IDE 一样）", map[bool]string{true: "直接做", false: "先问你"}[on]
	case "strict":
		on := value == "1"
		if err := s.state.update(func(p *persisted) { p.Settings.Strict = on }); err != nil {
			return err
		}
		target, shown = "严格模式（Kiro）", map[bool]string{true: "开", false: "关"}[on]
	case "auto_model":
		on := value == "1"
		if err := s.state.update(func(p *persisted) { p.Settings.NoAutoModel = !on }); err != nil {
			return err
		}
		target, shown = "自动选模型", map[bool]string{true: "开", false: "关"}[on]
	case "models_allowed":
		var ids []string
		for _, id := range strings.Split(value, ",") {
			if id = strings.TrimSpace(id); id != "" && modelIDRE.MatchString(id) {
				ids = append(ids, id)
			}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.ModelsAllowed = ids }); err != nil {
			return err
		}
		target, shown = "自动选模型的可用范围", map[bool]string{true: "全部", false: "已限定"}[len(ids) == 0]
	case "ide_login":
		on := value == "1"
		if on && (s.cfg.IDELogin == nil || !s.cfg.IDELogin.Present()) {
			return ErrWorkspace{"这台 Mac 上没有 Kiro IDE 的登录"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.KiroIDELogin = on }); err != nil {
			return err
		}
		if on {
			if res, err := s.cfg.IDELogin.Sync(ctx); err != nil {
				s.logf("console: ide login sync: %v", err)
			} else {
				s.logf("console: ide login sync: %s", res.Status)
			}
		}
		target, shown = "复用 Kiro IDE 的登录", map[bool]string{true: "开", false: "关"}[on]
	case "max_runs":
		n, err := strconv.Atoi(value)
		if err != nil || !slices.Contains(MaxRunsChoices, n) {
			return ErrWorkspace{"没有这个选项"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.MaxRuns = n }); err != nil {
			return err
		}
		target, shown = "同时最多做几个任务", strconv.Itoa(n)+" 件"
		if n < 0 {
			shown = "不限"
		}
	case "ide_push_to":
		if value != PushDM && value != PushGroup && value != PushBoth {
			return ErrWorkspace{"没有这个选项"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.IDEPushTo = value }); err != nil {
			return err
		}
		target, shown = "电脑上 Kiro IDE 做完时推到哪里", map[string]string{PushDM: "私聊", PushGroup: "群", PushBoth: "私聊和群"}[value]
	case "ide_push_group":
		name, err := s.setPushGroup(ctx, strings.TrimSpace(value))
		if err != nil {
			return err
		}
		target, shown = "电脑上 Kiro IDE 做完时推到的群", name
		if name == "" {
			shown = "不推到群"
		}
	case "proxy_fallback":
		model := strings.TrimSpace(value)
		if model != "" && !modelIDRE.MatchString(model) {
			return ErrWorkspace{"没有这个模型"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.ProxyFallback = model }); err != nil {
			return err
		}
		target, shown = "代理断了时临时用的模型", fallbackShown(model)
	case "proxy_addr":
		addr := strings.TrimSpace(value)
		if addr != "" {
			m, err := netproxy.Manual(addr)
			if err != nil {
				return ErrWorkspace{"代理地址的格式是 地址:端口，例如 127.0.0.1:7890"}
			}
			if !m.Reachable(ctx, 2*time.Second) {
				return ErrWorkspace{"连不上 " + m.HTTPS + "：先打开代理软件，再保存"}
			}
			addr = m.HTTPS
		}
		if err := s.state.update(func(p *persisted) { p.Settings.ProxyAddr = addr }); err != nil {
			return err
		}
		target, shown = "网络代理", addr
		if addr == "" {
			shown = "跟随系统"
		}
	case "quiet":
		if !slices.Contains(QuietChoices, value) {
			return ErrWorkspace{"没有这个选项"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.Quiet = value }); err != nil {
			return err
		}
		target, shown = "夜里的通知", QuietName(value)
	case "daily_hour":
		h, err := strconv.Atoi(value)
		if err != nil || !slices.Contains(DailyHours, h) {
			return ErrWorkspace{"没有这个时间"}
		}
		if err := s.state.update(func(p *persisted) { p.Settings.DailyHour = h }); err != nil {
			return err
		}
		target, shown = "每日小结的时间", strconv.Itoa(h)+" 点后"
	default:
		return ErrWorkspace{"不认识的设置"}
	}
	if err := s.tasks.AuditSetting(ctx, key, target, shown); err != nil {
		s.logf("audit setting: %v", err)
	}
	if s.cfg.Console != nil {
		s.cfg.Console.Notice(ctx, "setting", fmt.Sprintf("你在电脑上的控制台里把「%s」改成了：%s。", target, shown))
	}
	return nil
}

// appearanceShown is the console's 外观 as the page names it.
func appearanceShown(v string) string {
	if v == "light" || v == "dark" {
		return v
	}
	return "system"
}

// ApplyConsoleSettings applies the saved console settings to the running
// background; the app calls it once at start.
func (s *Service) ApplyConsoleSettings() {
	st := s.Settings()
	if s.cfg.Console != nil {
		s.cfg.Console.SetRoundGrant(!st.NoRoundGrant)
	}
}

// wtShown is a 工作站点 change in the audit record: what changed, no
// password.
func wtShown(args map[string]string) string {
	switch args["op"] {
	case "enable":
		return map[bool]string{true: "打开", false: "关闭"}[args["value"] == "1"]
	case "save_account":
		return "保存账号 " + args["id"]
	case "delete_account":
		return "删除账号 " + args["id"]
	case "save_site":
		return "保存站点 " + args["id"]
	case "delete_site":
		return "删除站点 " + args["id"]
	}
	return args["op"]
}

// evoBar is what the top bar says about the next generation.
func (s *Service) evoBar(ctx context.Context) *EvoBar {
	ev := s.cfg.Evolve
	if ev == nil {
		return nil
	}
	if p, err := ev.LatestPilot(ctx); err == nil && p != nil && p.State == "running" {
		left := time.UnixMilli(p.Ends).Sub(s.now())
		if s.now().UnixMilli() >= p.Ends {
			return &EvoBar{Kind: "switch", Text: "试用满一天，可以全部换"}
		}
		h := int(left.Hours() + 0.5)
		if h < 1 {
			h = 1
		}
		return &EvoBar{Kind: "trial", Text: fmt.Sprintf("试用中 · 剩 %d 小时", h), Hours: h}
	}
	c, err := ev.Latest(ctx)
	if err != nil || c == nil || c.State != "passed" || c.Version == strings.TrimSuffix(s.cfg.Version, "-dirty") {
		return nil
	}
	return &EvoBar{Kind: "up", Text: "下一代可以升级了"}
}
