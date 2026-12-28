package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/gitrepo"
)

// The first screen 「确认环境」 (prototypes/onboarding.html, design 一): one
// step that checks this Mac at once and picks the chat app, the AI helper
// and the folder for the owner; 「下一步」 (the step's action confirm)
// records all three in one go. The welcome, 「放到应用程序」, 「后台运行」,
// 「选聊天工具」, 「选 AI 助手」, 「选文件夹」 and 「AI 能做什么」 steps of the
// earlier wizard live on inside it: their checks stay, the application's
// location and the login item show as banners only when something is
// wrong.

const (
	// StageEnv, StageTry: the first and third screens; the second is
	// StageChat.
	StageEnv = "env"
	StageTry = "try"
	stepEnv  = "env"
)

// wizardOrder are the three screens of the setup wizard.
var wizardOrder = []string{StageEnv, StageChat, StageTry}

func init() {
	stageNames[StageEnv] = "确认环境"
	stageNames[StageTry] = "发消息试试"
	builtin[stepEnv] = Step{ID: stepEnv, Title: "确认环境", Heading: "欢迎使用 AgentRelay", Widget: "env", Next: "下一步",
		Why: "在手机 Lark 里说一句话，这台 Mac 上的 AI 就会去干活，做完把结果发回手机。",
		Adv: "检测只读本机的应用和 Kiro 的最近记录：/Applications 和 ~/Applications 里应用的 Info.plist；Kiro IDE 的 workspaceStorage、globalStorage/storage.json，~/.kiro/sessions 里会话的文件夹；以前的 Lark 桥接配置 ~/.kiro/lark-bot.env 只取 LARK_APP_ID 一行。点「下一步」时检查文件夹的读写和类型（git 仓库还是普通文件夹），把它加为这个 AI 助手的工作文件夹。"}
}

// Banner is a problem with this Mac shown above the wizard (the
// application's location, the login item); the page shows nothing when
// all is well.
type Banner struct {
	Code   string `json:"code"`
	Level  string `json:"level"` // "warn" or "bad"
	Title  string `json:"title"`
	Text   string `json:"text"`
	Button string `json:"button,omitempty"`
	// Step and Action are what the button posts: a check of Step when
	// Action is empty, else the act Action on Step.
	Step   string `json:"step,omitempty"`
	Action string `json:"action,omitempty"`
	Alt    string `json:"alt,omitempty"`     // a second, quieter button
	AltAct string `json:"alt_act,omitempty"` // its act on Step
}

// banners checks the application's location and the login item (in the
// background, cached) and returns what is wrong.
func (s *Service) banners(ctx context.Context) (out []Banner, known bool) {
	known = true
	st, err := s.appStatus(ctx)
	var skip bool
	s.state.read(func(p *persisted) { skip = p.Settings.SkipMove })
	moving := s.isRunning(stepMove)
	switch {
	case err != nil:
	case moving:
		out = append(out, Banner{Code: "moving", Level: "warn", Title: "正在把 AgentRelay 放进「应用程序」…", Text: "放好后会自动重新打开这一页。"})
	case st.Translocated:
		out = append(out, Banner{Code: "move_required", Level: "bad", Title: "AgentRelay 正从 macOS 的临时位置运行",
			Text: "重启后后台和安全检查都会找不到它。先把它放进「应用程序」再继续。", Button: "帮我放过去", Step: stepMove})
	case !st.InApplications && !skip:
		out = append(out, Banner{Code: "not_in_applications", Level: "warn", Title: "AgentRelay 还在「下载」文件夹里",
			Text: "公司电脑的安全软件可能会拦下它，放进「应用程序」更稳妥。", Button: "帮我放过去", Step: stepMove, Alt: "先不放", AltAct: "skipmove"})
	}
	if r, ok := s.lastResult(stepMove); ok && !moving {
		if f := withFixes(r, "").Failure(); f != nil && f.Fix != nil && (st.Translocated || !st.InApplications && !skip) {
			out = append(out, Banner{Code: f.Code, Level: "warn", Title: f.Fix.Title, Text: f.Fix.Text})
		}
	}
	r, ok := s.lastResult(stepBG)
	if !ok && !s.isRunning(stepBG) {
		_ = s.Check(stepBG)
	}
	if !ok {
		known = false
	} else if f := withFixes(r, "").Failure(); f != nil && f.Fix != nil {
		out = append(out, Banner{Code: f.Code, Level: "warn", Title: f.Fix.Title, Text: f.Fix.Text, Button: f.Fix.Button,
			Step: stepBG, Action: f.Fix.Action, Alt: "重新检查"})
	}
	return out, known
}

// EnvView is the data of the first screen.
type EnvView struct {
	// Scanning: a detection has not finished; the page shows the rows as
	// they come.
	Scanning  bool        `json:"scanning"`
	IM        IMApps      `json:"im"`
	Channel   string      `json:"channel"` // the selected chat app; "" until the owner picks one
	Channels  []envChoice `json:"channels"`
	Executor  string      `json:"executor"` // the selected AI helper
	Executors []readiness `json:"executors"`
	// Models are the owner's custom models, each an AI helper of its own
	// (第 6 版 04); a custom one selected is Executor "custom:<ID>".
	Models []ModelChoice `json:"models,omitempty"`
	// Adding is 「检查并保存」 of a custom model running; Added its result.
	Adding    bool          `json:"adding,omitempty"`
	Added     *Result       `json:"added,omitempty"`
	Folders   []Recent      `json:"folders"` // recently used, newest first
	Folder    *FolderGlance `json:"folder,omitempty"`
	OldBridge string        `json:"old_bridge,omitempty"`
	NoWindow  bool          `json:"no_window,omitempty"` // script mode: the folder is typed in
	SystemOK  bool          `json:"system_ok"`           // the location and the login item are fine
	Rules     string        `json:"rules"`
	// Login is the selected AI helper's login in the browser, started from
	// the first screen's 「登录」.
	Login loginState `json:"login"`
	// Quota is the Kiro account's credits when Kiro is selected and they
	// are known; the page mentions them only when nearly or all used.
	Quota *QuotaView `json:"quota,omitempty"`
}

type envChoice struct {
	ID string `json:"id"`
	Choice
}

// FolderGlance is the selected folder as the first screen shows it: the
// analysis 「下一步」 will add it with, and its uncommitted changes.
type FolderGlance struct {
	Path    string      `json:"path"`
	Name    string      `json:"name"`
	Source  string      `json:"source,omitempty"` // "ide", "cli", "picked" or "workspace"
	At      int64       `json:"at,omitempty"`
	Pending bool        `json:"pending"` // still being looked at
	Info    *FolderInfo `json:"info,omitempty"`
	Dirty   int         `json:"dirty"` // uncommitted changes of a git repository
	// Added: already a workspace folder of the selected AI helper.
	Added bool `json:"added,omitempty"`
	// Projects: the folder holds several projects (at least two git
	// repositories inside) and was not picked by the owner: the page asks
	// for one of them instead.
	Projects []Recent `json:"projects,omitempty"`
	// Broad: the home folder, a folder above it or the disk, refused.
	Broad bool `json:"broad,omitempty"`
	// Guarded: in Desktop, Documents or Downloads, which macOS asks about.
	Guarded bool `json:"guarded,omitempty"`
	// Config: the folder's Kiro hook and MCP files not let run yet; Kiro
	// does not start in the folder until the owner lets each run.
	Config []ConfigFile `json:"config,omitempty"`
}

// glance is a cached look at one folder for one executor.
type glance struct {
	at       time.Time
	info     FolderInfo
	dirty    int
	projects []Recent
	err      error
}

const glanceFor = 15 * time.Second

// envCache keeps the slower detections of the first screen.
type envCache struct {
	at      time.Time
	im      IMApps
	recent  map[string][]Recent // executor → its recent folders
	bridge  string
	glances map[string]*glance // executor + "\x00" + path
	pick    string             // the folder the owner selected on the first screen
}

const envCacheFor = 30 * time.Second

func (s *Service) envDetections() (IMApps, map[string][]Recent, string) {
	s.mu.Lock()
	c := s.env
	s.mu.Unlock()
	if c != nil && s.now().Sub(c.at) < envCacheFor {
		return c.im, c.recent, c.bridge
	}
	im := DetectIM(s.cfg.Home)
	recent := map[string][]Recent{
		Kiro:  RecentFolders(s.cfg.Home, s.cfg.DataDir, s.cfg.TmpDir),
		Codex: RecentCodexFolders(s.cfg.Home, s.cfg.DataDir, s.cfg.TmpDir),
	}
	bridge := OldBridgeApp(s.cfg.Home)
	s.mu.Lock()
	if s.env == nil {
		s.env = &envCache{glances: map[string]*glance{}}
	}
	s.env.at, s.env.im, s.env.recent, s.env.bridge = s.now(), im, recent, bridge
	s.mu.Unlock()
	return im, recent, bridge
}

func (s *Service) envPick() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.env == nil {
		return ""
	}
	return s.env.pick
}

func (s *Service) setEnvPick(path string) {
	s.mu.Lock()
	if s.env == nil {
		s.env = &envCache{glances: map[string]*glance{}}
	}
	s.env.pick = path
	s.mu.Unlock()
}

// lookAt returns the cached look at path for exec, starting one in the
// background when there is none or it is old.
func (s *Service) lookAt(path, exec string) (*glance, bool) {
	k := exec + "\x00" + path
	s.mu.Lock()
	if s.env == nil {
		s.env = &envCache{glances: map[string]*glance{}}
	}
	g := s.env.glances[k]
	s.mu.Unlock()
	if g != nil && s.now().Sub(g.at) < glanceFor {
		return g, true
	}
	s.goCheck("env/look:"+k, func(ctx context.Context) {
		info, err := s.AnalyseFolder(ctx, path, exec, 0)
		ng := &glance{at: s.now(), info: info, err: err}
		if err == nil && info.Kind() == KindGit {
			ng.dirty = s.dirtyCount(ctx, info.Path)
		}
		if err == nil && info.Kind() != KindGit {
			ng.projects = childProjects(info.Path)
		}
		s.mu.Lock()
		s.env.glances[k] = ng
		s.mu.Unlock()
	})
	return g, g != nil
}

// dirtyCount is the number of uncommitted changes (git status --porcelain),
// 0 when it cannot be told.
func (s *Service) dirtyCount(ctx context.Context, dir string) int {
	git, ok := s.findGit(ctx)
	if !ok {
		return 0
	}
	repo := gitrepo.Repo{Dir: dir, Git: git}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	cmd := repo.Command(ctx, false, nil, "status", "--porcelain")
	if s.observe != nil {
		s.observe(cmd.Path)
	}
	b, err := cmd.Output()
	if err != nil {
		return 0
	}
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if strings.TrimSpace(l) != "" {
			n++
		}
	}
	return n
}

// envExecutor is the AI helper the first screen selects: the flow's, else
// the one installed, logged in and used last, else one installed and
// logged in, else one installed, else none.
func envExecutor(f Flow, execs []readiness) string {
	if f.Executor != "" {
		return f.Executor
	}
	for _, r := range execs {
		if r.Ready && r.Recent {
			return r.Executor
		}
	}
	for _, r := range execs {
		if r.Ready {
			return r.Executor
		}
	}
	for _, r := range execs {
		if r.Found != nil {
			return r.Executor
		}
	}
	return ""
}

func (s *Service) readinessAll() ([]readiness, bool) {
	var execs []readiness
	known := true
	for _, ex := range Executors {
		r := readiness{Executor: ex, Name: displayName(ex)}
		if d, ok := s.lastDetection(ex); ok {
			r.Found = d.Best()
			if r.Found != nil && r.Found.Verified {
				r.LoggedIn, _ = s.loginKnown(ex, r.Found.RealPath)
			}
			r.Ready = r.Found != nil && r.Found.Verified && r.LoggedIn
		} else {
			known = false
		}
		execs = append(execs, r)
	}
	markRecent(execs, s.cfg.Home)
	return execs, known
}

// sessionDirs are where each helper keeps its sessions under the home
// directory: what changed there last tells which one the owner used last.
var sessionDirs = map[string]string{
	Kiro:   ".kiro/sessions",
	Codex:  ".codex/sessions",
	Claude: ".claude/projects",
}

// markRecent sets Recent on the installed helper whose session directory
// changed last. Only the directory and its direct entries are looked at.
func markRecent(execs []readiness, home string) {
	best, at := -1, time.Time{}
	for i, r := range execs {
		if r.Found == nil || home == "" {
			continue
		}
		if t := lastChange(filepath.Join(home, sessionDirs[r.Executor])); t.After(at) {
			best, at = i, t
		}
	}
	if best >= 0 {
		execs[best].Recent = true
	}
}

func lastChange(dir string) time.Time {
	var last time.Time
	fi, err := os.Stat(dir)
	if err != nil {
		return last
	}
	last = fi.ModTime()
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if info, err := e.Info(); err == nil && info.ModTime().After(last) {
			last = info.ModTime()
		}
	}
	return last
}

const rulesText = "AI 会直接看、改这个文件夹里的文件，跑测试和构建。推送代码、删东西、装新软件、连服务器这类要紧的事，会先在手机上问你。密码和密钥它碰不到。"

// viewEnv is the first screen's step.
func (s *Service) viewEnv(ctx context.Context, f Flow) StepView {
	v := s.base(stepEnv, StageEnv)
	execs, known := s.readinessAll()
	if !known && !s.isRunning(stepAI) {
		_ = s.Check(stepAI)
	}
	im, recents, bridge := s.envDetections()
	ev := EnvView{IM: im, Executors: execs, Folders: recents[Kiro], OldBridge: bridge, NoWindow: s.headless(), Rules: rulesText}
	ev.Scanning = !known || s.isRunning(stepAI)
	for _, id := range s.order {
		if f.Adding && f.Channel != id {
			if l, _ := s.effectiveFor(ctx, id); l != nil {
				continue
			}
		}
		ev.Channels = append(ev.Channels, envChoice{ID: id, Choice: s.chans[id].Choice()})
	}
	ev.Channel = f.Channel
	if ev.Channel == "" {
		if d := im.defaultChannel(); d != "" && s.chans[d] != nil {
			ev.Channel = d
		} else if len(ev.Channels) == 1 {
			ev.Channel = ev.Channels[0].ID
		}
	}
	ev.Executor = envExecutor(f, execs)
	ev.Models = s.modelChoices()
	ev.Adding = s.isRunning(addKey)
	if r, ok := s.lastResult(addKey); ok {
		ev.Added = &r
	}
	if f.Executor == Custom {
		ev.Executor = customPrefix + f.ModelRef
	}
	if ev.Executor != "" {
		recent := recents[ev.Executor] // what the chosen AI helper was used in
		ev.Folders = recent
		ev.Folder = s.envFolder(ctx, ev.Executor, recent)
		if ev.Folder != nil && ev.Folder.Pending {
			ev.Scanning = true
		}
	}
	// The page refreshes every second until the detections are in.
	v.Running = ev.Scanning || s.isRunning(stepPick)
	bs, sysKnown := s.banners(ctx)
	ev.SystemOK = sysKnown && len(bs) == 0
	for i := range ev.Executors {
		r := &ev.Executors[i]
		if r.Found != nil && r.Found.Verified {
			if lr, ok := s.lastResult("login-status/" + r.Executor + "/" + r.Found.RealPath); ok && r.LoggedIn {
				r.Account = shortAccount(lr.Note)
				if len(lr.Items) > 0 && lr.Items[0].Detail != "" {
					r.Account = lr.Items[0].Detail
				}
			}
		}
		r.InstallURL = officialInstallPage(r.Executor)
	}
	if ev.Executor != "" {
		ev.Login = s.loginState(ev.Executor)
		if ev.Login.Running {
			v.Running = true
		}
	}
	if ev.Executor == Kiro && s.cfg.Usage != nil {
		if u, _ := s.cfg.Usage(); u != nil {
			ev.Quota = &QuotaView{Known: true, Used: u.Used, Limit: u.Limit, Plan: u.Plan, At: u.At.UnixMilli()}
		}
	}
	v.Data = ev
	if st, err := s.appStatus(ctx); err == nil && st.Translocated {
		v.Block = "先把 AgentRelay 放进「应用程序」"
	}
	ws, _ := s.Workspaces(ctx, f.Executor)
	v.Done = s.acked(stepEnv) && f.Channel != "" && f.Executor != "" && len(ws) > 0
	v.CanNext = v.Block == ""
	return v
}

// envFolder is the folder the first screen shows as selected: the one the
// owner picked there, else the executor's first workspace folder, else the
// most recent one.
func (s *Service) envFolder(ctx context.Context, exec string, recent []Recent) *FolderGlance {
	ws, _ := s.Workspaces(ctx, exec)
	added := map[string]bool{}
	for _, w := range ws {
		for _, f := range w.Folders {
			added[f.Path] = true
		}
	}
	g := &FolderGlance{}
	s.mu.Lock()
	picked := s.folder
	s.mu.Unlock()
	pick := s.envPick()
	switch {
	case picked != nil && picked.Executor == exec && (pick == "" || pick == picked.Path):
		info := *picked
		info.Result = withFixes(info.Result, "")
		g.Path, g.Name, g.Source, g.Info = picked.Path, picked.Name, "picked", &info
	case pick != "":
		g.Path, g.Name, g.Source = pick, filepath.Base(pick), "picked"
		for _, r := range recent {
			if r.Path == pick {
				g.Source, g.At = r.Source, r.At
			}
		}
	case len(ws) > 0:
		g.Path, g.Name, g.Source = ws[0].Folders[0].Path, ws[0].Name, "workspace"
	case len(recent) > 0:
		g.Path, g.Name, g.Source, g.At = recent[0].Path, recent[0].Name, recent[0].Source, recent[0].At
	default:
		return nil
	}
	g.Added = added[g.Path]
	g.Broad, g.Guarded = tooBroad(g.Path, s.cfg.Home), guarded(g.Path, s.cfg.Home)
	if g.Info == nil {
		lk, ok := s.lookAt(g.Path, exec)
		switch {
		case !ok:
			g.Pending = true
		case lk.err != nil:
			info := FolderInfo{Executor: exec, Path: g.Path, Name: g.Name,
				Result: withFixes(Result{At: s.nowMs(), Items: chain(folderLabels, 0, Fail, "folder_unreadable")}, "")}
			g.Info = &info
		default:
			info := lk.info
			info.Result = withFixes(info.Result, "")
			g.Info, g.Dirty = &info, lk.dirty
			if g.Source != "picked" && g.Source != "workspace" && !g.Added {
				g.Projects = lk.projects
			}
		}
	} else if g.Info.Kind() == KindGit {
		if lk, ok := s.lookAt(g.Path, exec); ok {
			g.Dirty = lk.dirty
		} else {
			g.Pending = true // counting its uncommitted changes
		}
	}
	// Only 严格模式 runs Kiro in the sandbox the folder's hooks would step
	// out of; otherwise they run as in the IDE and nothing needs letting run.
	if exec == "kiro" && s.Settings().Strict && g.Info != nil && !g.Broad && len(g.Projects) == 0 && g.Info.Result.Failure() == nil {
		g.Config = s.pendingConfig(ctx, g.Info.Path)
	}
	return g
}

// confirmEnv is the first screen's 「下一步」: the chat app, the AI helper
// and the folder in one go. Any failure leaves the screen as it was, with
// the reason.
func (s *Service) confirmEnv(ctx context.Context, args map[string]string) error {
	channel, exec, folder, branch := args["channel"], args["executor"], strings.TrimSpace(args["folder"]), args["branch"]
	if s.chans[channel] == nil {
		return ErrWorkspace{"先选一个聊天工具"}
	}
	if ref, ok := strings.CutPrefix(exec, customPrefix); ok {
		if err := s.chooseCustom(ref); err != nil {
			return err
		}
		exec = Custom
	}
	if !validExecutor(exec) {
		return ErrWorkspace{"先选一个 AI 助手"}
	}
	if st, err := s.appStatus(ctx); err == nil && st.Translocated {
		return ErrWorkspace{"先把 AgentRelay 放进「应用程序」：点上面的「帮我放过去」"}
	}
	if folder == "" {
		return ErrWorkspace{"先选一个干活的文件夹"}
	}
	if !filepath.IsAbs(folder) {
		return ErrWorkspace{"文件夹要写完整路径，以 / 开头"}
	}
	ws, err := s.Workspaces(ctx, exec)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(folder)
	if err != nil {
		return ErrWorkspace{"找不到这个文件夹，换一个"}
	}
	if tooBroad(real, s.cfg.Home) {
		return ErrWorkspace{"不能把整个主目录交给 AI，选一个具体的项目"}
	}
	have := false
	for _, w := range ws {
		for _, f := range w.Folders {
			have = have || f.Path == filepath.Clean(real)
		}
	}
	if !have {
		info, err := s.AnalyseFolder(ctx, real, exec, 0)
		if err != nil {
			return ErrWorkspace{"打不开这个文件夹，换一个"}
		}
		if f := withFixes(info.Result, "").Failure(); f != nil {
			msg := "这个文件夹没通过检查"
			if f.Fix != nil {
				msg = f.Fix.Title + "：" + f.Fix.Text
			}
			return ErrWorkspace{msg}
		}
		name := info.Name
		for i := 2; info.Taken && i < 100; i++ {
			name = info.Name + "-" + strconv.Itoa(i)
			taken, err := nameTaken(ctx, s.db, exec, name, 0)
			if err != nil {
				return err
			}
			info.Taken = taken
		}
		if _, err := s.AddFolder(ctx, info, name, branch); err != nil {
			var we ErrWorkspace
			if errors.As(err, &we) && we.Reason == "请选一个默认分支" {
				return ErrWorkspace{"这个 git 仓库要选一个默认分支（推送和开 PR 时不碰它）"}
			}
			return err
		}
		s.cancelPending()
	}
	if err := s.setFlow(func(f *Flow) {
		if exec != Custom {
			f.ModelRef = ""
		}
		f.Channel, f.Executor = channel, exec
	}); err != nil {
		return err
	}
	for _, k := range []string{stepWelcome, stepRules, stepEnv} {
		if err := s.ack(k); err != nil {
			return err
		}
	}
	_, _ = s.wizardProfile(ctx)
	_ = s.Check(stepInstall)
	return nil
}

// envAct runs the first screen's buttons.
func (s *Service) envAct(ctx context.Context, a ActionRequest) error {
	switch a.Value {
	case "confirm":
		return s.confirmEnv(ctx, a.Args)
	case "pick": // 「选别的文件夹…」
		exec := a.Args["executor"]
		if exec == "" {
			exec = s.flow().Executor
		}
		s.setEnvPick("")
		return s.pickFolder(exec, 0)
	case "pickpath":
		exec := a.Args["executor"]
		if exec == "" {
			exec = s.flow().Executor
		}
		s.setEnvPick(strings.TrimSpace(a.Args["path"]))
		return s.pathFolder(exec, a.Args["path"], 0)
	case "folder": // a recommended folder
		path := strings.TrimSpace(a.Args["path"])
		if path == "" || !filepath.IsAbs(path) {
			return ErrWorkspace{"没有这个文件夹"}
		}
		s.cancelPending()
		s.setEnvPick(path)
		return nil
	case "trust_config": // 「允许」 for a Kiro hook or MCP file of the folder shown
		folder := strings.TrimSpace(a.Args["folder"])
		if folder == "" || !filepath.IsAbs(folder) || tooBroad(folder, s.cfg.Home) || !within(a.Args["path"], folder) {
			return ErrWorkspace{"这个文件不在这个文件夹里"}
		}
		return s.trustIn(ctx, folder, a.Args["path"], a.Args["sha256"])
	case "relook": // 「我提交了，再看一眼」
		s.mu.Lock()
		if s.env != nil {
			s.env.glances = map[string]*glance{}
		}
		s.mu.Unlock()
		return nil
	}
	return ErrWorkspace{"不认识的操作"}
}

// shortAccount is accountKind's words shortened for the first screen's one
// line (「Kiro · 公司账号」), when there is no email.
func shortAccount(kind string) string {
	for k, v := range map[string]string{"IAM Identity Center": "公司账号", "Builder ID": "AWS Builder ID", "Google": "Google 账号",
		"GitHub": "GitHub 账号", "ChatGPT": "ChatGPT 账号", "API key": "API key"} {
		if strings.Contains(kind, k) {
			return v
		}
	}
	return ""
}
