package app

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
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
	full  func() bool       // 完全权限 is on
	logf  func(format string, args ...any)
	mu    sync.Mutex
	n     int64 // the alerts' keys
}

// allowWrite lets a write go without asking: with the owner's 完全权限, a
// write to a non-prod work site goes through; a prod write is always
// confirmed (the dialog treats prod as critical), full access or not.
func (k *wtAsk) allowWrite(_ wt.Caller, w wt.Write) bool {
	return k.full != nil && k.full() && w.Site.Env != wt.EnvProd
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
	// ctx ends when the owner answered on the phone or in the console:
	// the alert is closed then (GUIDismiss; osascript is killed).
	dctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), wt.IDEWait+30*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()
	k.mu.Lock()
	k.n++
	key := "wt-" + strconv.FormatInt(k.n, 10)
	k.mu.Unlock()
	var r control.ConfirmResult
	var err error
	if k.queue != nil {
		done := make(chan struct{})
		defer close(done)
		go func() {
			select {
			case <-done:
			case <-ctx.Done():
				// Answered elsewhere: the alert goes away.
				dctx, dcancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer dcancel()
				_, _ = k.queue.Submit(dctx, control.GUIDismiss, control.DismissParams{Key: key})
			}
		}()
		var raw json.RawMessage
		raw, err = k.queue.Submit(dctx, control.GUIConfirm, control.ConfirmParams{Title: title, Message: msg,
			Critical: w.Site.Env == wt.EnvProd, TimeoutSec: int(wt.IDEWait.Seconds()), Key: key})
		if err == nil {
			err = json.Unmarshal(raw, &r)
		}
	} else {
		r, err = osaConfirm(dctx, title, msg, w.Site.Env == wt.EnvProd)
	}
	switch {
	case ctx.Err() != nil:
		return wt.Verdict{Why: "在别处回答了"}
	case err != nil:
		k.logf("wt: confirmation dialog: %v", err)
		var ge *control.GUIError
		if errors.As(err, &ge) && ge.Code == control.GUIUnsupported {
			return wt.Verdict{NotShown: true, Why: "这个版本的 AgentRelay 窗口进程弹不出确认框，请重新打开 AgentRelay"}
		}
		return wt.Verdict{NotShown: true, Why: "确认框没能弹出来"}
	case r.Approved:
		return wt.Verdict{OK: true}
	case r.TimedOut:
		return wt.Verdict{TimedOut: true, Why: "主人在 " + strconv.Itoa(int(wt.IDEWait.Minutes())) + " 分钟内没有点，按不允许处理"}
	}
	return wt.Verdict{Why: "主人点了不允许"}
}

// askPhone puts a write from this Mac in the notification chat too, with
// 允许 and 不允许 (wt.Options.AskPhone).
func (k *wtAsk) askPhone(ctx context.Context, id int64, w wt.Write) bool {
	o := k.sys.Ops
	if o == nil {
		return false
	}
	word := scheduler.NoticeWorkSiteWrite
	if w.Site.Env == wt.EnvProd {
		word = scheduler.NoticeWorkSiteWriteProd
	}
	_, msg := dialogText(w)
	msg = strings.Replace(msg, "看清站点和环境再点「允许」；"+strconv.Itoa(int(wt.IDEWait.Minutes()))+" 分钟没点按不允许处理。",
		"电脑上也弹了同样的确认框，在哪边点都行，只认第一次；"+strconv.Itoa(int(wt.IDEWait.Minutes()))+" 分钟没人点按不允许处理。"+
			"也可以回复「允许 "+strconv.FormatInt(id, 10)+"」或「不允许 "+strconv.FormatInt(id, 10)+"」。", 1)
	return o.Ask(ctx, word, msg, id)
}

// tellPhone says how a write asked in the chat ended elsewhere.
func (k *wtAsk) tellPhone(ctx context.Context, text string) {
	if k.sys.Ops != nil {
		k.sys.Ops.Notice(ctx, scheduler.NoticeWorkSiteWriteDone, text)
	}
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
		"看清站点和环境再点「允许」；" + strconv.Itoa(int(wt.IDEWait.Minutes())) + " 分钟没点按不允许处理。"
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

// directHosts are the work sites' hosts the AI may reach directly (with a
// cookie the owner gave it), not only through agentrelay wt: the non-prod
// sites' while the owner's 完全权限 is on; prod sites stay behind wt, which
// asks about every write.
func (sys *System) directHosts() []string {
	if sys.fullAccess == nil || !sys.fullAccess() {
		return nil
	}
	return sys.WT.NonProdHosts()
}

// workSitesPolicy is policy.WorkSites of the moment: nil while 工作站点
// is off.
func (sys *System) workSitesPolicy(appData, home, bundle string) *policy.WorkSites {
	hosts := sys.WT.Hosts()
	if hosts == nil {
		return nil
	}
	on, _ := sys.WT.Egress()
	ws := &policy.WorkSites{Hosts: hosts, Egress: on, Direct: sys.directHosts(),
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
	allow := append(append(append(append([]string(nil), egress.Defaults...), extra...), r.Hosts...), sys.directHosts()...)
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
