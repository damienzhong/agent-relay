package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"syscall"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/ops"
	"agentrelay/internal/task"
)

// lineFixes say what to do about a paused line, by pause reason (design
// 「线路暂停」 and 「需要你回到电脑前」).
var lineFixes = map[string]string{
	"login_expired":          "双击 AgentRelay.app，在引导页「连接 AI 助手」重新登录，点「我已登录，检查一下」",
	"version_unverified":     "装回已验证的版本（kiro-cli 3.8.2、codex-cli 0.174.0），再在引导页重新做一次真实运行验证",
	"guard_selfcheck_failed": "双击 AgentRelay.app，在引导页重新做一次真实运行验证；应用移动过的话先确认它在「应用程序」里",
	"config_check_failed":    "双击 AgentRelay.app，在引导页重新做一次真实运行验证",
	"dependency_missing":     "程序可能被安全软件隔离了，请先联系安全团队，不要自己重装绕过；依赖恢复后会自动恢复接单",
}

var keptReasons = map[string]string{
	"busy": "还有进行中或排队的轮次", "undo_window": "放回后 7 天内还能撤回", "changes": "里面有没提交（git）或没放回（普通文件夹）的改动",
	"error": "检查或清理时出错",
}

// openReadOnly opens the database without migrating or writing it; nil
// when there is none yet.
func openReadOnly(dir string) (*sql.DB, error) {
	path := app.DatabasePath(dir)
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	return sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(5000)")
}

// checkSetup is what task 20 added to doctor: the lines with their pause
// reasons, the executors' paths, versions and logins, the workspaces, the
// copies the daily cleanup kept, and whether the simulated channel is on.
// st is the background's status, nil when it does not run.
func (c *cli) checkSetup(dir string, st *control.Status) []finding {
	db, err := openReadOnly(dir)
	if err != nil {
		return nil // checkDatabase reports it
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	var fs []finding
	fs = append(fs, c.checkLines(ctx, db, st)...)
	fs = append(fs, c.checkExecutors(ctx, db)...)
	fs = append(fs, checkWorkspaces(ctx, db)...)
	fs = append(fs, checkCopies(ctx, db, st)...)
	if st != nil && st.DevChat != "" {
		fs = append(fs, finding{level: "warn", name: "模拟渠道", text: "已启用（" + st.DevChat + "）：后台以 --dev 运行，真实的 Lark 和钉钉没有连接",
			fix: "开发和走查结束后停掉这个后台，用 agentrelay start 或双击 AgentRelay.app 启动正式的后台"})
	} else {
		fs = append(fs, finding{level: "ok", name: "模拟渠道", text: "没有启用"})
	}
	return fs
}

func (c *cli) checkLines(ctx context.Context, db *sql.DB, st *control.Status) []finding {
	lines := []control.Line(nil)
	if st != nil {
		lines = st.Lines
	} else {
		rows, err := db.QueryContext(ctx, `SELECT b.channel, e.executor, s.line_state, COALESCE(s.pause_reason, '')
			FROM setup_profile s JOIN binding b ON b.id = s.binding_id JOIN executor_profile e ON e.id = s.executor_profile_id
			WHERE s.effective = 1 ORDER BY b.channel, s.id`)
		if err != nil {
			return []finding{{level: "warn", name: "线路", text: "读不到：" + err.Error()}}
		}
		defer rows.Close()
		for rows.Next() {
			var l control.Line
			if err := rows.Scan(&l.Channel, &l.Executor, &l.State, &l.PauseReason); err != nil {
				return []finding{{level: "warn", name: "线路", text: "读不到：" + err.Error()}}
			}
			lines = append(lines, l)
		}
	}
	if len(lines) == 0 {
		return []finding{{level: "warn", name: "线路", text: "还没有配置好的线路", fix: "双击 AgentRelay.app，按引导页配置聊天工具和 AI 助手"}}
	}
	intake := ""
	if st != nil {
		intake = st.Intake
	} else {
		_ = db.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&intake)
	}
	var fs []finding
	if intake == "paused" {
		fs = append(fs, finding{level: "warn", name: "接单", text: "已暂停：新任务和接着做只回一句「已暂停接单」",
			fix: "在引导页「已配置」里打开接单开关，或在私聊里发 /resume"})
	}
	for _, l := range lines {
		f := finding{level: "ok", name: "线路 " + name(channelNames, l.Channel) + " → " + name(executorNames, l.Executor), text: lineStateText(l.State, intake)}
		switch {
		case l.State == "paused":
			f.level = "fail"
			f.text += "（" + name(pauseReasons, l.PauseReason) + "）"
			f.fix = lineFixes[l.PauseReason]
			if f.fix == "" {
				f.fix = "双击 AgentRelay.app，按引导页提示处理"
			}
		case l.State != "active":
			f.level = "warn"
			f.fix = "双击 AgentRelay.app，把这条线路配置完"
		}
		if l.Connection != "" {
			f.text += "，连接 " + l.Connection
			if l.Connection != "online" && f.level == "ok" {
				f.level = "warn"
			}
		}
		if l.Login != "" {
			f.text += "，登录 " + l.Login
		}
		fs = append(fs, f)
	}
	return fs
}

// checkExecutors checks each executor configuration a line uses: the CLI
// is there and executable with a verified version (the dependency
// check's own probe), and the official login check passes.
func (c *cli) checkExecutors(ctx context.Context, db *sql.DB) []finding {
	rows, err := db.QueryContext(ctx, `SELECT DISTINCT e.executor, e.cli_path, e.cli_version, e.home_dir FROM executor_profile e
		JOIN setup_profile s ON s.executor_profile_id = e.id WHERE s.effective = 1 ORDER BY e.executor, e.id`)
	if err != nil {
		return []finding{{level: "warn", name: "执行器", text: "读不到：" + err.Error()}}
	}
	type prof struct{ exec, cli, version, home string }
	var ps []prof
	for rows.Next() {
		var p prof
		if err := rows.Scan(&p.exec, &p.cli, &p.version, &p.home); err != nil {
			rows.Close()
			return []finding{{level: "warn", name: "执行器", text: "读不到：" + err.Error()}}
		}
		ps = append(ps, p)
	}
	rows.Close()
	home, _ := os.UserHomeDir()
	var fs []finding
	for _, p := range ps {
		f := finding{level: "ok", name: "执行器 " + name(executorNames, p.exec), text: p.cli + "（" + p.version + "）"}
		if problem := (ops.Prober{Home: home}).Executor(ctx, task.Executor(p.exec), p.cli, p.home); problem != "" {
			f.level, f.text = "fail", f.text+"："+problem
			f.fix = lineFixes["dependency_missing"]
			fs = append(fs, f)
			continue
		}
		if ok, err := loggedIn(ctx, p.exec, p.cli, p.home, home); err != nil {
			f.level, f.text = "warn", f.text+"，登录查不了："+err.Error()
		} else if !ok {
			f.level, f.text, f.fix = "fail", f.text+"，没有登录或登录已过期", lineFixes["login_expired"]
		} else {
			f.text += "，已登录"
		}
		fs = append(fs, f)
	}
	return fs
}

// loggedIn runs the executor's own login check (kiro-cli whoami, codex
// login status); its output is not shown (it names the account).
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

// checkWorkspaces checks that every live workspace is a folder doctor can
// read and write (the background's access is checked the same way on the
// setup page).
func checkWorkspaces(ctx context.Context, db *sql.DB) []finding {
	rows, err := db.QueryContext(ctx, `SELECT name, real_path, kind FROM workspace WHERE removed_at IS NULL ORDER BY id`)
	if err != nil {
		return []finding{{level: "warn", name: "工作区", text: "读不到：" + err.Error()}}
	}
	defer rows.Close()
	var fs []finding
	for rows.Next() {
		var n, path, kind string
		if err := rows.Scan(&n, &path, &kind); err != nil {
			return []finding{{level: "warn", name: "工作区", text: "读不到：" + err.Error()}}
		}
		f := finding{level: "ok", name: "工作区 " + n, text: path + "（" + map[string]string{"git": "git 仓库", "plain": "普通文件夹"}[kind] + "），能读写"}
		fi, err := os.Stat(path)
		switch {
		case err != nil || !fi.IsDir():
			f.level, f.text = "fail", path+" 不在了"
			f.fix = "把文件夹放回原处，或在引导页的「已配置」里移除这个工作区"
		case syscall.Access(path, 0o4|0o2) != nil:
			f.level, f.text = "fail", path+" 没有读写权限"
			f.fix = "打开「系统设置 → 隐私与安全性 → 文件与文件夹」，允许 AgentRelay 访问这个位置"
		default:
			if _, err := os.ReadDir(path); err != nil {
				f.level, f.text = "fail", path+" 读不了："+err.Error()
				f.fix = "打开「系统设置 → 隐私与安全性 → 文件与文件夹」，允许 AgentRelay 访问这个位置"
			}
		}
		fs = append(fs, f)
	}
	if len(fs) == 0 {
		fs = append(fs, finding{level: "warn", name: "工作区", text: "还没有添加", fix: "双击 AgentRelay.app，在引导页添加一个文件夹"})
	}
	return fs
}

// checkCopies lists the copies idle for 7 days that are still there: the
// daily cleanup's reasons when the background runs, a count otherwise.
func checkCopies(ctx context.Context, db *sql.DB, st *control.Status) []finding {
	if st != nil {
		if len(st.Kept) == 0 {
			return []finding{{level: "ok", name: "副本", text: "没有 7 天没动、还没清理的副本"}}
		}
		var fs []finding
		for _, k := range st.Kept {
			fs = append(fs, finding{level: "warn", name: fmt.Sprintf("副本 #%d", k.Number),
				text: fmt.Sprintf("%s 起没有活动，还留着：%s", k.LastActivity.Local().Format("01-02 15:04"), name(keptReasons, k.Reason)),
				fix:  "回到电脑合并（git）或在手机上放回（普通文件夹）后，每天的清理会删掉它"})
		}
		return fs
	}
	var n int
	cutoff := time.Now().Add(-7 * 24 * time.Hour).UnixMilli()
	if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM task WHERE copy_state = 'ready' AND last_activity_at < ?`, cutoff).Scan(&n); err != nil {
		return []finding{{level: "warn", name: "副本", text: "读不到：" + err.Error()}}
	}
	if n == 0 {
		return []finding{{level: "ok", name: "副本", text: "没有 7 天没动、还没清理的副本"}}
	}
	return []finding{{level: "warn", name: "副本", text: fmt.Sprintf("%d 个副本 7 天没有活动，还没清理（后台没在运行，看不到原因）", n),
		fix: "启动后台后再运行 agentrelay doctor；有改动的副本不会被自动删除"}}
}
