package main

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	_ "modernc.org/sqlite"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/launchd"
	"agentrelay/internal/redact"
)

// finding is one line of doctor's report.
type finding struct {
	level string // ok, warn, fail
	name  string
	text  string
	fix   string
}

var marks = map[string]string{"ok": "✓", "warn": "!", "fail": "✗"}

// cmdDoctor checks the background, the database, the lines with their
// pause reasons, the executors (path, version, login), the workspaces, the
// copies the daily cleanup kept, the simulated channel, the login item,
// the app's location and the socket permissions. Every line is screened
// for credentials before it is printed.
func (c *cli) cmdDoctor(args []string) int {
	dir, ok := c.flags("doctor", args, nil)
	if !ok {
		return 2
	}
	running, fs := c.checkBackground(dir)
	var st *control.Status
	if running {
		if r, err := c.call(dir, control.Request{Op: control.OpStatus}); err == nil {
			st = r.Status
		}
	}
	fs = append(fs, checkDatabase(dir))
	fs = append(fs, c.checkSetup(dir, st)...)
	fs = append(fs, c.checkLoginItem(), c.checkLocation(), checkPermissions(dir, running))
	failed := false
	for _, f := range fs {
		c.printf("%s %s：%s\n", marks[f.level], redact.Screen(f.name), redact.Screen(f.text))
		if f.fix != "" {
			c.printf("    怎么办：%s\n", redact.Screen(f.fix))
		}
		failed = failed || f.level == "fail"
	}
	if failed {
		return 1
	}
	return 0
}

func (c *cli) checkBackground(dir string) (bool, []finding) {
	r, err := c.call(dir, control.Request{Op: control.OpPing})
	switch {
	case err == nil:
		return true, []finding{{level: "ok", name: "后台", text: fmt.Sprintf("%s（pid %d，版本 %s）", name(stateNames, r.State), r.PID, r.Version)}}
	case errors.Is(err, control.ErrNotRunning):
		return false, []finding{{level: "fail", name: "后台", text: "没有运行", fix: "运行 agentrelay start，或双击 AgentRelay.app"}}
	case control.IsRefused(err):
		return false, []finding{{level: "fail", name: "后台", text: "control.sock 拒绝了这个进程（" + err.Error() + "）",
			fix: "在「终端」里直接运行 agentrelay doctor，不要在 AI 助手或沙箱里运行"}}
	default:
		return false, []finding{{level: "fail", name: "后台", text: "连不上：" + err.Error(), fix: "运行 agentrelay stop 再运行 agentrelay start"}}
	}
}

// checkDatabase opens the database read-only, so doctor never migrates or
// writes it.
func checkDatabase(dir string) finding {
	path := app.DatabasePath(dir)
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		return finding{level: "warn", name: "数据库", text: "还没有数据库（后台从来没有启动过）", fix: "双击 AgentRelay.app"}
	}
	db, err := sql.Open("sqlite", "file:"+(&url.URL{Path: path}).EscapedPath()+"?mode=ro&_pragma=busy_timeout(5000)")
	if err == nil {
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var version, tables int
		if err = db.QueryRowContext(ctx, "PRAGMA user_version").Scan(&version); err == nil {
			err = db.QueryRowContext(ctx, "SELECT count(*) FROM sqlite_master WHERE type = 'table'").Scan(&tables)
		}
		if err == nil {
			return finding{level: "ok", name: "数据库", text: fmt.Sprintf("能打开（结构版本 %d，%d 张表）", version, tables)}
		}
	}
	return finding{level: "fail", name: "数据库", text: "打不开：" + err.Error(), fix: "先运行 agentrelay stop；不要删除数据库文件，把这段输出发给开发者"}
}

func (c *cli) checkLoginItem() finding {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	loaded, err := launchd.Loaded(ctx, c.launchctl, c.uid)
	switch {
	case err != nil:
		return finding{level: "warn", name: "登录项", text: "查不到：" + err.Error()}
	case !loaded:
		return finding{level: "fail", name: "登录项", text: "后台没有注册为登录项，或在「系统设置 → 通用 → 登录项」里被关掉了，开机后不会自动启动",
			fix: "双击 AgentRelay.app 重新注册；如果是被关掉的，打开「系统设置 → 通用 → 登录项」，把 AgentRelay 打开"}
	}
	return finding{level: "ok", name: "登录项", text: "已注册（" + launchd.Label + "）"}
}

func (c *cli) checkLocation() finding {
	exe, err := c.executable()
	if err == nil {
		exe, err = filepath.EvalSymlinks(exe)
	}
	if err != nil {
		return finding{level: "warn", name: "应用位置", text: "读不到程序位置：" + err.Error()}
	}
	home, _ := os.UserHomeDir()
	return locationFinding(exe, home)
}

// locationFinding judges where the app is: /Applications or
// ~/Applications is recommended (R8.4), a translocated path must be moved.
// The GUI process asks SecTranslocateIsTranslocatedURL; the CLI recognizes
// the path macOS translocates to.
func locationFinding(exe, home string) finding {
	bundle, ok := app.AppBundle(exe)
	switch {
	case !ok:
		return finding{level: "warn", name: "应用位置", text: "这个 agentrelay 不在 AgentRelay.app 里（开发构建：" + exe + "）"}
	case strings.Contains(bundle, "/AppTranslocation/"):
		return finding{level: "fail", name: "应用位置", text: "应用正从 macOS 的临时隔离位置运行（App Translocation），重启后登录项和钩子都会失效",
			fix: "双击 AgentRelay.app，在引导页第一步把它移到「应用程序」文件夹"}
	case bundle == "/Applications/AgentRelay.app" || (home != "" && bundle == filepath.Join(home, "Applications", "AgentRelay.app")):
		return finding{level: "ok", name: "应用位置", text: bundle}
	}
	return finding{level: "warn", name: "应用位置", text: bundle + "，不是推荐的位置",
		fix: "移到「应用程序」文件夹（/Applications）后，公司的安全软件更容易按固定路径放行；双击应用，在引导页第一步可以一键移过去"}
}

func checkPermissions(dir string, running bool) finding {
	problems := app.CheckFiles(dir)
	if running {
		for _, sock := range []string{app.ControlSocket(dir), app.GuardSocket(dir)} {
			if _, err := os.Lstat(sock); errors.Is(err, os.ErrNotExist) {
				problems = append(problems, filepath.Base(sock)+" 不存在")
			}
		}
	}
	if len(problems) > 0 {
		return finding{level: "fail", name: "文件权限", text: strings.Join(problems, "；"), fix: "运行 agentrelay stop 再运行 agentrelay start，后台会重新创建 socket 并收紧目录权限"}
	}
	if !running {
		return finding{level: "ok", name: "文件权限", text: "数据目录只有你能访问（后台没有运行，没有检查 socket）"}
	}
	return finding{level: "ok", name: "文件权限", text: "数据目录 0700，control.sock 和 guard.sock 0600"}
}
