package app

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/control"
	"agentrelay/internal/egress"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/secret"
	"agentrelay/internal/task"
	"agentrelay/internal/wt"
)

// wtAsk asks the owner about a work site write (wt.Options.Confirm): a
// phone task's in its chat (scheduler.ConfirmWorkSite), anything else on
// this Mac with an alert of the window process, or of osascript when no
// AgentRelay.app runs it (an install by script, --dev).
type wtAsk struct {
	sys   *System
	queue *control.GUIQueue // nil: osascript
	logf  func(format string, args ...any)
}

func (k *wtAsk) confirm(ctx context.Context, c wt.Caller, w wt.Write) wt.Verdict {
	if c.Phone {
		sched := k.sys.Scheduler
		if sched == nil {
			return wt.Verdict{Why: "后台还在启动"}
		}
		ok, why := sched.ConfirmWorkSite(ctx, c.PID, w.Summary(), wt.PhoneWait)
		return wt.Verdict{OK: ok, Why: why}
	}
	title, msg := dialogText(w)
	ctx, cancel := context.WithTimeout(ctx, wt.IDEWait+30*time.Second)
	defer cancel()
	var r control.ConfirmResult
	var err error
	if k.queue != nil {
		var raw json.RawMessage
		raw, err = k.queue.Submit(ctx, control.GUIConfirm, control.ConfirmParams{Title: title, Message: msg,
			Critical: w.Site.Env == wt.EnvProd, TimeoutSec: int(wt.IDEWait.Seconds())})
		if err == nil {
			err = json.Unmarshal(raw, &r)
		}
	} else {
		r, err = osaConfirm(ctx, title, msg, w.Site.Env == wt.EnvProd)
	}
	switch {
	case err != nil:
		k.logf("wt: confirmation dialog: %v", err)
		var ge *control.GUIError
		if errors.As(err, &ge) && ge.Code == control.GUIUnsupported {
			return wt.Verdict{Why: "这个版本的 AgentRelay 窗口进程弹不出确认框，请重新打开 AgentRelay"}
		}
		return wt.Verdict{Why: "确认框没能弹出来"}
	case r.Approved:
		return wt.Verdict{OK: true}
	case r.TimedOut:
		return wt.Verdict{Why: "主人在 2 分钟内没有点，按不允许处理"}
	}
	return wt.Verdict{Why: "主人点了不允许"}
}

// dialogText is the alert's title and text: the request as wt will send
// it.
func dialogText(w wt.Write) (title, msg string) {
	body := strings.TrimPrefix(w.Summary(), wt.ConfirmPrefix)
	first, rest, _ := strings.Cut(body, "\n")
	title = "AI 想在工作站点上做写操作"
	if w.Site.Env == wt.EnvProd {
		title = "AI 想在生产环境的工作站点上做写操作"
	}
	msg = "站点：" + first + "\n\n" + rest + "\n\n这是 AgentRelay 按 AI 真正要发的请求列出来的，只放行这一个请求。" +
		"看清站点和环境再点「允许」；2 分钟没点按不允许处理。"
	return title, msg
}

// osaConfirm is the alert through osascript: 不允许 is the default and
// the cancel button, and it gives up after wt.IDEWait.
func osaConfirm(ctx context.Context, title, msg string, critical bool) (control.ConfirmResult, error) {
	icon := "caution"
	if critical {
		icon = "stop"
	}
	script := []string{"on run argv",
		`set r to display dialog (item 1 of argv) with title (item 2 of argv) buttons {"不允许", "允许"} default button "不允许" ` +
			`cancel button "不允许" with icon ` + icon + ` giving up after ` + strconv.Itoa(int(wt.IDEWait.Seconds())),
		`if gave up of r then return "timeout"`,
		`return button returned of r`, "end run"}
	var args []string
	for _, l := range script {
		args = append(args, "-e", l)
	}
	out, err := exec.CommandContext(ctx, "/usr/bin/osascript", append(args, msg, title)...).Output()
	var ee *exec.ExitError
	if errors.As(err, &ee) && strings.Contains(string(ee.Stderr), "-128") {
		return control.ConfirmResult{}, nil // 不允许 (the cancel button)
	}
	if err != nil {
		return control.ConfirmResult{}, err
	}
	switch strings.TrimSpace(string(out)) {
	case "允许":
		return control.ConfirmResult{Approved: true}, nil
	case "timeout":
		return control.ConfirmResult{TimedOut: true}, nil
	}
	return control.ConfirmResult{}, nil
}

// wtNotify tells the owner in the notification chat that a site's login
// is gone.
func (sys *System) wtNotify(ctx context.Context, text string) {
	if sys.Ops != nil {
		sys.Ops.Notice(ctx, scheduler.NoticeWorkSiteLogin, text)
	}
}

// browserProfiles are where the owner's own browsers keep their logins
// (home-relative): with 工作站点 on the AI may not read them either.
var browserProfiles = []string{
	"Library/Application Support/Google",
	"Library/Application Support/Chromium",
	"Library/Application Support/Microsoft Edge",
	"Library/Application Support/BraveSoftware",
	"Library/Application Support/Arc",
	"Library/Application Support/Vivaldi",
	"Library/Application Support/Firefox",
	"Library/Cookies",
	"Library/Containers/com.apple.Safari/Data/Library/Cookies",
}

// workSitesPolicy is policy.WorkSites of the moment: nil while 工作站点
// is off.
func (sys *System) workSitesPolicy(appData, home, bundle string) *policy.WorkSites {
	hosts := sys.WT.Hosts()
	if hosts == nil {
		return nil
	}
	on, _ := sys.WT.Egress()
	ws := &policy.WorkSites{Hosts: hosts, Egress: on,
		Secrets: []string{sys.WT.ProfileDir(), filepath.Join(appData, secret.FileName)},
		Guarded: []string{filepath.Join(appData, wt.ConfigFile), sys.WT.SkillDir(), DatabasePath(appData),
			DatabasePath(appData) + "-wal", DatabasePath(appData) + "-shm", filepath.Join(appData, "kiro-home"),
			filepath.Join(appData, "kiro-home-ide")}}
	for _, p := range browserProfiles {
		ws.Secrets = append(ws.Secrets, filepath.Join(home, p))
	}
	if bundle != "" {
		ws.Guarded = append(ws.Guarded, bundle)
	}
	return ws
}

// wtEgress starts the outbound limit of a phone task's run while it is
// on (scheduler.Config.Egress): its own proxy, the hosts always allowed,
// the owner's and the workspace's git remotes; every refused host is
// recorded once per run (egress_blocked).
func (sys *System) wtEgress(ctx context.Context, r scheduler.EgressRun) (netproxy.Settings, func(), bool, error) {
	on, extra := sys.WT.Egress()
	if !on {
		return netproxy.Settings{}, nil, false, nil
	}
	allow := append(append(append([]string(nil), egress.Defaults...), extra...), r.Hosts...)
	p, err := egress.Start(egress.Run{Allow: allow, Upstream: r.Upstream, Logf: sys.logf,
		Blocked: func(host string) {
			sys.WT.Blocked(host, r.Task)
			if err := sys.Store.AppendAudit(context.Background(), task.AuditEvent{Type: "egress_blocked", TaskNumber: r.Task, RunID: r.Run,
				Target: host, Decision: "denied", DecisionSource: "phone"}); err != nil {
				sys.logf("egress: audit: %v", err)
			}
		}})
	if err != nil {
		return netproxy.Settings{}, nil, true, err
	}
	return p.Settings(), p.Close, true, nil
}
