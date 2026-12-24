package doctor

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/appmode"
	"agentrelay/internal/control"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/kiroconfig"
	"agentrelay/internal/launchd"
	"agentrelay/internal/ops"
	"agentrelay/internal/task"
)

// Names shown for channels, executors, line states and pause reasons
// (also by `agentrelay status`).
var (
	ChannelNames  = map[string]string{"lark": "Lark", "dingtalk": "钉钉"}
	ExecutorNames = map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}
	lineStates    = map[string]string{
		"active": "可以接单", "paused": "已暂停", "draft": "配置中", "waiting_for_owner": "等你确认绑定", "verifying": "验通中",
	}
	PauseReasons = map[string]string{
		"login_expired": "执行器登录过期", "version_unverified": "执行器版本太旧",
		"guard_selfcheck_failed": "钩子自检没通过", "config_check_failed": "配置检查没通过", "dependency_missing": "依赖缺失",
	}
)

// connWords and loginWords are a line's connection and login
// (control.Line).
var (
	connWords  = map[string]string{"online": "连接在线", "connecting": "正在连接", "offline": "连接断开"}
	loginWords = map[string]string{"ok": "已登录", "expired": "登录过期", "unknown": "登录状态未知"}
)

// Name is m[k], or k when m has none.
func Name(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

// LineStateText is a line's state; an active line does not take tasks
// while the intake switch is off.
func LineStateText(state, intake string) string {
	if state == "active" && intake == "paused" {
		return "线路正常，接单已暂停"
	}
	return Name(lineStates, state)
}

// lineFixes say what to do about a paused line, by pause reason (design
// 「线路暂停」 and 「需要你回到电脑前」); lineHints the same on the console.
var lineFixes = map[string]string{
	"login_expired":          appmode.Open() + "，在引导页「连接 AI 助手」重新登录，点「我已登录，检查一下」",
	"version_unverified":     "更新到可用的版本（kiro-cli " + kiro.MinVersion + "、codex-cli " + codexapp.MinVersion + "、Claude Code " + claude.MinVersion + "，或更新的），再在引导页重新做一次真实运行验证",
	"guard_selfcheck_failed": appmode.Open() + "，在引导页重新做一次真实运行验证；应用移动过的话先确认它在「应用程序」里",
	"config_check_failed":    appmode.Open() + "，在引导页重新做一次真实运行验证",
	"dependency_missing":     "程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过；依赖恢复后会自动恢复接单",
}

var lineHints = map[string]string{
	"login_expired":          "AI 助手的登录过期了，重新登录一次",
	"version_unverified":     "AI 助手的版本太旧，更新后在「连接」里重新试跑验证",
	"guard_selfcheck_failed": "安全检查没通过，在「连接」里重新试跑验证；应用移动过的话先确认它在「应用程序」里",
	"config_check_failed":    "在「连接」里重新试跑验证",
	"dependency_missing":     lineFixes["dependency_missing"],
}

var lineActions = map[string]string{"login_expired": ActLogin, "version_unverified": ActConn, "guard_selfcheck_failed": ActConn,
	"config_check_failed": ActConn}

// checkDatabase opens the database read-only, so the check never migrates
// or writes it.
func checkDatabase(ctx context.Context, path string) Finding {
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return Finding{Level: Warn, Name: "数据库", Text: "还没有数据库（后台从来没有启动过）", Fix: appmode.Open()}
	}
	db, err := openReadOnly(path)
	if err == nil {
		defer db.Close()
		ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		var version, tables int
		if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err == nil {
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables)
		}
		if err == nil {
			return Finding{Level: OK, Name: "数据库", Text: fmt.Sprintf("能打开（结构版本 %d，%d 张表）", version, tables)}
		}
	}
	return Finding{Level: Fail, Name: "数据库", Text: "打不开：" + err.Error(), Fix: "先运行 agentrelay stop；不要删除数据库文件，把这段输出发给开发者",
		Hint: "不要删除数据库文件。在「帮助」里复制诊断信息，发给帮你安装的人"}
}

// CheckTeamTasks lists the AI team's dispatches under way (协作任务): task,
// member, session and how long it has run, as of now. Stopping the
// background or installing now would interrupt them.
func CheckTeamTasks(ts []control.TeamTask, now time.Time) Finding {
	if len(ts) == 0 {
		return Finding{Level: OK, Name: "协作任务", Text: "没有正在执行的"}
	}
	var parts []string
	for _, t := range ts {
		session := t.Session
		if session == "" {
			session = "新的专属会话"
		}
		parts = append(parts, fmt.Sprintf("%s %s（%s · %s，会话 %s，已执行 %s）", t.Code, t.Title, t.Member, Name(ExecutorNames, t.Tool), session, now.Sub(t.Since).Round(time.Second)))
	}
	return Finding{Level: OK, Name: "协作任务", Text: fmt.Sprintf("%d 件正在执行：", len(ts)) + strings.Join(parts, "；") +
		"。停后台或装新版前先等它们做完，或在「AI 团队 → 协作任务」里暂停"}
}

// CheckLines checks the lines: st's when the background runs, else the
// database's.
func CheckLines(ctx context.Context, db *sql.DB, st *control.Status) []Finding {
	lines := []control.Line(nil)
	if st != nil {
		lines = st.Lines
	} else {
		rows, err := db.QueryContext(ctx, `SELECT b.channel, e.executor, s.line_state, COALESCE(s.pause_reason, '')
			FROM setup_profile s JOIN binding b ON b.id = s.binding_id JOIN executor_profile e ON e.id = s.executor_profile_id
			WHERE s.effective = 1 ORDER BY b.channel, s.id`)
		if err != nil {
			return []Finding{{Level: Warn, Name: "线路", Text: "读不到：" + err.Error()}}
		}
		defer rows.Close()
		for rows.Next() {
			var l control.Line
			if err := rows.Scan(&l.Channel, &l.Executor, &l.State, &l.PauseReason); err != nil {
				return []Finding{{Level: Warn, Name: "线路", Text: "读不到：" + err.Error()}}
			}
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return []Finding{{Level: Warn, Name: "线路", Text: "还没有配置好的线路", Fix: appmode.Open() + "，按引导页配置聊天工具和 AI 助手",
			Hint: "在「连接」里连上聊天工具和 AI 助手", Action: ActConn}}
	}
	intake := ""
	if st != nil {
		intake = st.Intake
	} else if db != nil {
		_ = db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&intake)
	}
	var fs []Finding
	if intake == "paused" {
		fs = append(fs, Finding{Level: Warn, Name: "接单", Text: "已暂停：新任务和接着做只回一句「已暂停接单」",
			Fix: "在引导页「已配置」里打开接单开关，或在私聊里发 /resume", Hint: "打开右上角的「接活」开关，或在私聊里发 /resume"})
	}
	for _, l := range lines {
		f := Finding{Level: OK, Name: "线路 " + Name(ChannelNames, l.Channel) + " → " + Name(ExecutorNames, l.Executor), Text: LineStateText(l.State, intake)}
		switch {
		case l.State == "paused":
			f.Level = Fail
			f.Text += "（" + Name(PauseReasons, l.PauseReason) + "）"
			f.Fix, f.Hint, f.Action = lineFixes[l.PauseReason], lineHints[l.PauseReason], lineActions[l.PauseReason]
			if f.Fix == "" {
				f.Fix, f.Hint, f.Action = appmode.Open()+"，按引导页提示处理", "在「连接」里按提示处理", ActConn
			}
		case l.State != "active":
			f.Level = Warn
			f.Fix, f.Hint, f.Action = appmode.Open()+"，把这条线路配置完", "在「连接」里把这条线路配置完", ActConn
		}
		if l.Connection != "" {
			f.Text += "，" + Name(connWords, l.Connection)
			if l.Connection != "online" && f.Level == OK {
				f.Level = Warn
			}
			switch l.ConnectionCode {
			case "secret_missing", "bad_credentials", "refused":
				f.Text += "（" + l.ConnectionCode + "）"
				if f.Fix == "" {
					f.Fix = appmode.Open() + "，在「已配置」里这条线路点「重新配置应用」，重新贴一次应用凭据"
					f.Hint, f.Action = "在「连接」里这条线路点「重新配置应用」，重新贴一次应用凭据", ActConn
				}
			}
		}
		if l.Login != "" {
			f.Text += "，" + Name(loginWords, l.Login)
		}
		fs = append(fs, f)
	}
	return fs
}

// checkExecutors checks each executor configuration a line uses: the CLI
// is there and executable with a verified version (the dependency check's
// own probe), and the official login check passes. It returns the
// executors it found too.
func checkExecutors(ctx context.Context, db *sql.DB, home string) ([]string, []Finding) {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT e.executor, e.cli_path, e.cli_version, e.home_dir FROM executor_profile e
		JOIN setup_profile s ON s.executor_profile_id = e.id WHERE s.effective = 1 ORDER BY e.executor, e.id`)
	if err != nil {
		return nil, []Finding{{Level: Warn, Name: "执行器", Text: "读不到：" + err.Error()}}
	}
	type prof struct{ exec, cli, version, home string }
	var ps []prof
	for rows.Next() {
		var p prof
		if err := rows.Scan(&p.exec, &p.cli, &p.version, &p.home); err != nil {
			rows.Close()
			return nil, []Finding{{Level: Warn, Name: "执行器", Text: "读不到：" + err.Error()}}
		}
		ps = append(ps, p)
	}
	rows.Close()
	if home == "" {
		home, _ = os.UserHomeDir()
	}
	var execs []string
	var fs []Finding
	for _, p := range ps {
		execs = append(execs, p.exec)
		if p.exec == "claude" {
			// The version a run uses, when an update deleted the saved one.
			if cur := claude.Current(p.cli); cur != p.cli {
				if real, version, err := claude.Resolve(cur, []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin"}); err == nil {
					p.cli, p.version = real, version
				}
			}
		}
		if p.exec == "codex" {
			// The version a run uses: an update may have replaced the saved one.
			if real, version, err := codexapp.Resolve(p.cli); err == nil {
				p.cli, p.version = real, version
			}
		}
		f := Finding{Level: OK, Name: "执行器 " + Name(ExecutorNames, p.exec), Text: p.cli + "（" + p.version + "）"}
		if problem := (ops.Prober{Home: home}).Executor(ctx, task.Executor(p.exec), p.cli, p.home); problem != "" {
			f.Level, f.Text = Fail, f.Text+"："+problem
			f.Fix, f.Hint = lineFixes["dependency_missing"], lineHints["dependency_missing"]
			fs = append(fs, f)
			continue
		}
		if ok, err := loggedIn(ctx, p.exec, p.cli, p.home, home); err != nil {
			f.Level, f.Text = Warn, f.Text+"，登录查不了："+err.Error()
		} else if !ok {
			f.Level, f.Text = Fail, f.Text+"，没有登录或登录已过期"
			f.Fix, f.Hint, f.Action = lineFixes["login_expired"], lineHints["login_expired"], ActLogin
		} else {
			f.Text += "，已登录"
		}
		fs = append(fs, f)
	}
	return execs, fs
}

// loggedIn runs the executor's own login check (kiro-cli whoami, codex
// login status, claude auth status); its output is not shown (it names the account).
func loggedIn(ctx context.Context, executor, cli, profileHome, home string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	env := []string{"HOME=" + home, "PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8"}
	var cmd *exec.Cmd
	switch executor {
	case "kiro":
		cmd = exec.CommandContext(ctx, cli, "whoami")
		if profileHome != "" {
			env = append(env, "KIRO_HOME="+profileHome)
		}
	case "codex":
		cmd = exec.CommandContext(ctx, cli, "login", "status")
		if profileHome != "" {
			env = append(env, "CODEX_HOME="+profileHome)
		}
	case "claude":
		in, known := claude.LoggedIn(ctx, cli, append(env, "USER="+os.Getenv("USER")), home)
		if !known {
			return false, errors.New("claude auth status 没有给出结果")
		}
		return in, nil
	default:
		return false, fmt.Errorf("不认识的执行器 %s", executor)
	}
	cmd.Env = env
	err := cmd.Run()
	var exit *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &exit):
		return false, nil
	}
	return false, err
}

var folderHint = "把文件夹放回原处，或在「连接」里移除这个文件夹"

// checkWorkspaces checks that every live workspace is a folder the check
// can read and write (the background's access is checked the same way on
// the setup page).
func checkWorkspaces(ctx context.Context, db *sql.DB) []Finding {
	rows, err := db.QueryContext(ctx, `SELECT w.name, r.real_path, r.kind FROM workspace w
		JOIN workspace_root r ON r.workspace_id = w.id WHERE w.removed_at IS NULL AND r.removed_at IS NULL ORDER BY w.id, r.ordinal`)
	if err != nil {
		return []Finding{{Level: Warn, Name: "工作区", Text: "读不到：" + err.Error()}}
	}
	defer rows.Close()
	const privacy = "打开「系统设置 → 隐私与安全性 → 文件与文件夹」，允许 AgentRelay 访问这个位置"
	var fs []Finding
	for rows.Next() {
		var n, path, kind string
		if err := rows.Scan(&n, &path, &kind); err != nil {
			return []Finding{{Level: Warn, Name: "工作区", Text: "读不到：" + err.Error()}}
		}
		f := Finding{Level: OK, Name: "工作区 " + n, Text: path + "（" + map[string]string{"git": "git 仓库", "plain": "普通文件夹"}[kind] + "），能读写"}
		fi, err := os.Stat(path)
		switch {
		case err != nil || !fi.IsDir():
			f.Level, f.Text = Fail, path+" 不在了"
			f.Fix, f.Hint, f.Action = "把文件夹放回原处，或在引导页的「已配置」里移除这个工作区", folderHint, ActConn
		case syscall.Access(path, 0o4|0o2) != nil:
			f.Level, f.Text, f.Fix, f.Hint = Fail, path+" 没有读写权限", privacy, privacy
		default:
			if _, err := os.ReadDir(path); err != nil {
				f.Level, f.Text, f.Fix, f.Hint = Fail, path+" 读不了："+err.Error(), privacy, privacy
			}
		}
		fs = append(fs, f)
	}
	if len(fs) == 0 {
		fs = append(fs, Finding{Level: Warn, Name: "工作区", Text: "还没有添加", Fix: appmode.Open() + "，在引导页添加一个文件夹",
			Hint: "在「连接」里添加一个文件夹", Action: ActConn})
	}
	return fs
}

// checkKiroConfig warns about each live Kiro workspace whose first folder
// has hook or MCP configuration files the owner has not let run, or changed
// since: the Kiro executor does not start there (design「Kiro 执行器」工作区
// 里的钩子和 MCP 配置). Workspaces without such files are not listed.
func checkKiroConfig(ctx context.Context, db *sql.DB) []Finding {
	trusted := map[string]string{}
	rows, err := db.QueryContext(ctx, `SELECT path, sha256 FROM kiro_config_trust`)
	if err != nil {
		return []Finding{{Level: Warn, Name: "Kiro 钩子和 MCP 配置", Text: "读不到放行记录：" + err.Error()}}
	}
	for rows.Next() {
		var p, sum string
		if rows.Scan(&p, &sum) == nil {
			trusted[p] = sum
		}
	}
	rows.Close()
	rows, err = db.QueryContext(ctx, `SELECT w.name, r.real_path FROM workspace w JOIN workspace_root r ON r.workspace_id = w.id
		WHERE w.removed_at IS NULL AND w.executor = 'kiro' AND r.removed_at IS NULL
		AND r.ordinal = (SELECT MIN(ordinal) FROM workspace_root WHERE workspace_id = w.id AND removed_at IS NULL)
		ORDER BY w.id`)
	if err != nil {
		return []Finding{{Level: Warn, Name: "Kiro 钩子和 MCP 配置", Text: "读不到工作区：" + err.Error()}}
	}
	defer rows.Close()
	var fs []Finding
	for rows.Next() {
		var name, path string
		if err := rows.Scan(&name, &path); err != nil {
			continue
		}
		files, err := kiroconfig.Scan(path)
		if err != nil {
			fs = append(fs, Finding{Level: Fail, Name: "工作区 " + name, Text: "检查不了 .kiro/hooks 和 .kiro/settings，Kiro 不会在这里开工"})
			continue
		}
		if n := len(kiroconfig.Untrusted(files, trusted)); n > 0 {
			fs = append(fs, Finding{Level: Fail, Name: "工作区 " + name,
				Text:   fmt.Sprintf("有 %d 个 Kiro 钩子或 MCP 配置没放行（或放行后改过），Kiro 不会在这里开工", n),
				Fix:    appmode.Open() + "，在「已配置」的工作区里看过后放行，或者改用 Codex",
				Hint:   "在「连接」的文件夹里看过后放行，或者改用 Codex",
				Action: ActConn})
		}
	}
	return fs
}

func checkLoginItem(ctx context.Context, cfg Config) Finding {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	const loginItems = "打开「系统设置 → 通用 → 登录项」，在「允许在后台」里打开 AgentRelay"
	svc, loaded, err := launchd.Lookup(ctx, cfg.Launchctl, cfg.UID)
	switch {
	case err != nil:
		return Finding{Level: Warn, Name: "登录项", Text: "查不到：" + err.Error()}
	case !loaded && !fileExists(cfg.AgentPlist):
		return Finding{Level: Fail, Name: "登录项", Text: "后台还没有添加为后台项目，开机后不会自动启动",
			Fix: appmode.Install() + "，它会添加后台项目并启动后台", Hint: "退出后重新打开 AgentRelay.app，它会添加后台项目"}
	case !loaded:
		return Finding{Level: Fail, Name: "登录项", Text: "后台项目没有加载，可能在「系统设置 → 通用 → 登录项」里被关掉了，开机后不会自动启动",
			Fix: loginItems + "，然后" + appmode.Open(), Hint: loginItems}
	case svc.Path != cfg.AgentPlist:
		return Finding{Level: Warn, Name: "登录项", Text: "后台还是旧版本的注册方式（" + svc.Path + "），覆盖安装后可能启动不了",
			Fix: appmode.Install() + "，它会改用 " + cfg.AgentPlist, Hint: "退出后重新打开 AgentRelay.app，它会改用新的注册方式"}
	}
	if cfg.Executable != "" && cfg.Bundle != nil {
		if _, inApp := cfg.Bundle(cfg.Executable); inApp && svc.Program != cfg.Executable {
			return Finding{Level: Warn, Name: "登录项", Text: "后台项目启动的是 " + svc.Program + "，不是这个应用里的 agentrelay",
				Fix: appmode.Install() + "，它会把后台项目改到这个位置", Hint: "退出后重新打开这个 AgentRelay.app，它会把后台项目改到这里"}
		}
	}
	return Finding{Level: OK, Name: "登录项", Text: "已加载（" + launchd.Label + "，" + svc.Program + "）"}
}

// LocationFinding judges where the app is: /Applications or
// ~/Applications is recommended (R8.4), a translocated path must be moved.
// The GUI process asks SecTranslocateIsTranslocatedURL; this recognizes
// the path macOS translocates to.
func LocationFinding(exe, home string, appBundle func(string) (string, bool)) Finding {
	bundle, ok := appBundle(exe)
	switch {
	case !ok && scriptInstall(exe):
		// The script mode (scripts/install-cli.sh) has no app, so nothing to move.
		return Finding{Level: OK, Name: "应用位置", Text: "没有 AgentRelay.app，程序在 " + exe + "（脚本安装）"}
	case !ok:
		return Finding{Level: Warn, Name: "应用位置", Text: "这个 agentrelay 不在 AgentRelay.app 里（开发构建：" + exe + "）"}
	case strings.Contains(bundle, "/AppTranslocation/"):
		return Finding{Level: Fail, Name: "应用位置", Text: "应用正从 macOS 的临时隔离位置运行（App Translocation），重启后登录项和钩子都会失效",
			Fix: appmode.Open() + "，在引导页第一步把它移到「应用程序」文件夹", Hint: "把 AgentRelay.app 拖到「应用程序」文件夹，再重新打开"}
	case bundle == "/Applications/AgentRelay.app" || (home != "" && bundle == filepath.Join(home, "Applications", "AgentRelay.app")):
		return Finding{Level: OK, Name: "应用位置", Text: bundle}
	}
	return Finding{Level: Warn, Name: "应用位置", Text: bundle + "，不是推荐的位置",
		Fix:  "移到「应用程序」文件夹（/Applications）后，公司的安全软件更容易按固定路径放行；" + appmode.Open() + "，在引导页第一步可以一键移过去",
		Hint: "移到「应用程序」文件夹后，公司的安全软件更容易按固定路径放行"}
}

// scriptInstall is the program scripts/install-cli.sh puts in place.
func scriptInstall(exe string) bool {
	return strings.HasSuffix(filepath.ToSlash(filepath.Dir(exe)), "/Application Support/AgentRelay/bin")
}

func checkPermissions(cfg Config) Finding {
	running := cfg.Status != nil
	problems := cfg.Files()
	if running {
		for _, sock := range cfg.Sockets {
			if _, err := os.Lstat(sock); errors.Is(err, os.ErrNotExist) {
				problems = append(problems, filepath.Base(sock)+" 不存在")
			}
		}
	}
	if len(problems) > 0 {
		return Finding{Level: Fail, Name: "文件权限", Text: strings.Join(problems, "；"),
			Fix:  "运行 agentrelay stop 再运行 agentrelay start，后台会重新创建 socket，收紧目录和密钥文件的权限",
			Hint: "退出 AgentRelay 再重新打开，后台会重新创建 socket，收紧目录和密钥文件的权限"}
	}
	if !running {
		return Finding{Level: OK, Name: "文件权限", Text: "数据目录只有你能访问（后台没有运行，没有检查 socket）"}
	}
	return Finding{Level: OK, Name: "文件权限", Text: "数据目录 0700，control.sock、guard.sock 和密钥文件 secrets.json 0600"}
}

// checkIDEHook: the program the IDE push's global hook file runs is there
// (a file written by a go test pointed to its temporary binary, and every
// push from the IDE failed). false when there is no such file.
func checkIDEHook(home string) (Finding, bool) {
	path := filepath.Join(home, ".kiro", "hooks", idesessions.HookName+".json")
	data, err := os.ReadFile(path)
	if err != nil {
		return Finding{}, false
	}
	prog, ok := idesessions.HookProgram(data)
	if !ok {
		return Finding{}, false // the owner's own file
	}
	name := "IDE 做完推到手机"
	if idesessions.TestProgram(prog) {
		return Finding{Level: Fail, Name: name, Text: "钩子文件指向一个测试用的临时程序，IDE 做完时推不到手机",
			Fix: "重启 AgentRelay 会自动改正；或在控制台「通知」里关掉再打开「电脑上 Kiro IDE 做完时推到手机」", Hint: path}, true
	}
	if fi, err := os.Stat(prog); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 {
		return Finding{Level: Fail, Name: name, Text: "钩子文件指向的程序不在了，IDE 做完时推不到手机",
			Fix: "重启 AgentRelay 会自动改正；或在控制台「通知」里关掉再打开「电脑上 Kiro IDE 做完时推到手机」", Hint: path + " → " + prog}, true
	}
	return Finding{Level: OK, Name: name, Text: "钩子文件指向的程序在"}, true
}
