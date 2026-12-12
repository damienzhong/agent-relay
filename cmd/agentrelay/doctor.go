package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/appmode"
	"agentrelay/internal/control"
	"agentrelay/internal/doctor"
	"agentrelay/internal/netproxy"
)

var marks = map[string]string{doctor.OK: "✓", doctor.Warn: "!", doctor.Fail: "✗"}

// cmdDoctor checks the background, then everything internal/doctor
// checks (the database, the lines with their pause reasons, the executors
// and their model services, the workspaces, the simulated channel, the
// login item, the app's location, the socket permissions, the power).
// Every line is screened for credentials.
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
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	fs = append(doctor.Screen(fs), doctor.Run(ctx, c.doctorConfig(dir, st))...)
	for _, f := range fs {
		c.printf("%s %s：%s\n", marks[f.Level], f.Name, f.Text)
		if f.Fix != "" {
			c.printf("    怎么办：%s\n", f.Fix)
		}
	}
	if doctor.Failed(fs) {
		return 1
	}
	return 0
}

// doctorConfig is the check's configuration for the data directory dir.
func (c *cli) doctorConfig(dir string, st *control.Status) doctor.Config {
	home, _ := os.UserHomeDir()
	cfg := doctor.Config{DataDir: dir, Home: home, DBPath: app.DatabasePath(dir), Status: st,
		Bundle: app.AppBundle, Launchctl: c.launchctl, UID: c.uid, AgentPlist: c.agentPlist,
		Files: func() []string { return app.CheckFiles(dir) }, Sockets: []string{app.ControlSocket(dir), app.GuardSocket(dir)},
		Proxy: netproxy.System, Dial: c.dial, Power: c.power}
	if exe, err := c.executable(); err == nil {
		if exe, err = filepath.EvalSymlinks(exe); err == nil {
			cfg.Executable = exe
		}
	}
	return cfg
}

func (c *cli) checkBackground(dir string) (bool, []doctor.Finding) {
	r, err := c.call(dir, control.Request{Op: control.OpPing})
	switch {
	case err == nil:
		return true, []doctor.Finding{{Level: doctor.OK, Name: "后台", Text: fmt.Sprintf("%s（pid %d，版本 %s）", name(stateNames, r.State), r.PID, r.Version)}}
	case errors.Is(err, control.ErrNotRunning):
		return false, []doctor.Finding{{Level: doctor.Fail, Name: "后台", Text: "没有运行", Fix: appmode.Start()}}
	case control.IsRefused(err):
		return false, []doctor.Finding{{Level: doctor.Fail, Name: "后台", Text: "control.sock 拒绝了这个进程（" + err.Error() + "）",
			Fix: "在「终端」里直接运行 agentrelay doctor，不要在 AI 助手或沙箱里运行"}}
	default:
		return false, []doctor.Finding{{Level: doctor.Fail, Name: "后台", Text: "连不上：" + err.Error(), Fix: "运行 agentrelay stop 再运行 agentrelay start"}}
	}
}
