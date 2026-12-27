package main

import (
	"agentrelay/internal/appmode"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/control"
	"agentrelay/internal/doctor"
	"agentrelay/internal/launchd"
	"agentrelay/internal/netproxy"
)

// cli runs the background subcommands (serve, setup, start, stop, status,
// doctor, ide-notify). Everything they reach outside the process is a field,
// so tests can replace it.
type cli struct {
	stdout, stderr io.Writer
	stdin          io.Reader
	getenv         func(string) string
	launchctl      launchd.Runner
	uid            int
	// agentPlist is the LaunchAgent definition the GUI process writes
	// (launchd.PlistPath).
	agentPlist string
	// open opens a URL in the default browser.
	open func(url string) error
	// executable is this program's path.
	executable func() (string, error)
	serve      func(ctx context.Context, opts app.Options) error
	// signals is the context serve runs under: cancelled on SIGTERM and
	// SIGINT.
	signals func() (context.Context, context.CancelFunc)
	// startWait bounds the wait for the background to be ready; stopWait
	// the wait for it to be gone.
	startWait, stopWait time.Duration
	// stopPoll is how often stop checks whether the tasks are done;
	// stopRefresh how often it lists them again (with how long they have
	// run) when the list has not changed.
	stopPoll, stopRefresh time.Duration
	// dial and power replace doctor's model service check and pmset
	// (tests); nil is the real ones.
	dial  func(ctx context.Context, p netproxy.Settings, host string) error
	power func(ctx context.Context) (string, error)
}

func newCLI() *cli {
	return &cli{
		stdout: os.Stdout, stderr: os.Stderr, stdin: os.Stdin, getenv: os.Getenv,
		launchctl: launchd.Exec, uid: os.Getuid(), agentPlist: agentPlist(),
		open:       func(url string) error { return exec.Command("/usr/bin/open", url).Run() },
		executable: os.Executable,
		serve:      app.Run,
		signals: func() (context.Context, context.CancelFunc) {
			return signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		},
		startWait:   30 * time.Second,
		stopWait:    app.DefaultStopTimeout + 15*time.Second,
		stopPoll:    3 * time.Second,
		stopRefresh: time.Minute,
	}
}

func agentPlist() string {
	home, _ := os.UserHomeDir()
	return launchd.PlistPath(home)
}

func fileExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

// background is the subcommand table; main dispatches these names here.
var background = map[string]func(c *cli, args []string) int{
	"serve":      (*cli).cmdServe,
	"setup":      (*cli).cmdSetup,
	"start":      (*cli).cmdStart,
	"stop":       (*cli).cmdStop,
	"status":     (*cli).cmdStatus,
	"doctor":     (*cli).cmdDoctor,
	"ide-notify": (*cli).cmdIDENotify,
	"wt":         (*cli).cmdWT,
	"cleanup":    (*cli).cmdCleanup,
	// install.sh, install-cli.sh and AgentRelay.app ask these before an
	// install over an earlier one (install.go).
	"install-survey": (*cli).cmdInstallSurvey,
	"install-reset":  (*cli).cmdInstallReset,
}

func (c *cli) run(name string, args []string) int { return background[name](c, args) }

func (c *cli) printf(format string, args ...any) { fmt.Fprintf(c.stdout, format, args...) }
func (c *cli) errorf(format string, args ...any) { fmt.Fprintf(c.stderr, format, args...) }

// flags parses --data-dir and the subcommand's own flags; it returns the
// data directory, or false after printing why not.
func (c *cli) flags(name string, args []string, define func(fs *flag.FlagSet)) (string, bool) {
	fs := flag.NewFlagSet(name, flag.ContinueOnError)
	fs.SetOutput(c.stderr)
	dataDir := fs.String("data-dir", "", "应用数据目录（开发和测试用；也可以设 "+app.EnvDataDir+"）")
	if define != nil {
		define(fs)
	}
	if err := fs.Parse(args); err != nil {
		return "", false
	}
	if fs.NArg() > 0 {
		c.errorf("多余的参数：%s\n", strings.Join(fs.Args(), " "))
		return "", false
	}
	dir, err := app.DataDir(*dataDir, c.getenv)
	if err != nil {
		c.errorf("错误：%v\n", err)
		return "", false
	}
	return dir, true
}

func (c *cli) call(dir string, req control.Request) (control.Reply, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	return control.Call(ctx, app.ControlSocket(dir), req)
}

// cmdServe is the background itself, as launchd starts it.
func (c *cli) cmdServe(args []string) int {
	var foreground, dev bool
	var devAddr, pageAddr string
	var pilot int64
	dir, ok := c.flags("serve", args, func(fs *flag.FlagSet) {
		fs.Int64Var(&pilot, "pilot", 0, "进化用：作为试用中的下一代，只接这次试用（编号）的团队；由正在用的这一代启动")
		fs.BoolVar(&foreground, "foreground", false, "日志写到 stderr，不写日志文件（开发和测试用，不经 launchd）")
		fs.BoolVar(&dev, "dev", false, "用本机模拟渠道（devchat）代替真实渠道，并由它代答选文件夹等窗口请求；只能和 --foreground 一起用")
		fs.StringVar(&devAddr, "dev-addr", "", "模拟渠道的监听地址，默认 127.0.0.1 上系统分配的端口")
		fs.StringVar(&pageAddr, "page-addr", "", "引导页和控制台的监听地址（只和 --dev 一起用），默认 127.0.0.1 上系统分配的端口")
	})
	if !ok {
		return 2
	}
	if (dev || devAddr != "" || pageAddr != "") && !foreground || pageAddr != "" && !dev {
		c.errorf("--dev 只能和 --foreground 一起用：模拟渠道只给开发和走查用，不随 launchd 启动。\n")
		return 2
	}
	logger := log.New(c.stderr, "", log.LstdFlags)
	if pilot > 0 {
		// 先给一个团队试用一天: the generation in use started it, its
		// output in the data directory's evolve/.
		ctx, stop := c.signals()
		defer stop()
		if err := app.RunPilot(ctx, app.PilotOptions{DataDir: dir, Version: version, Pilot: pilot, Log: logger}); err != nil {
			logger.Printf("serve --pilot: %v", err)
			c.errorf("试用进程出错退出：%v\n", err)
			return 1
		}
		return 0
	}
	if !foreground {
		f, err := openLog(app.LogPath(dir))
		if err != nil {
			c.errorf("错误：打不开日志文件：%v\n", err)
			return 1
		}
		defer f.Close()
		logger = log.New(f, "", log.LstdFlags)
	}
	ctx, stop := c.signals()
	defer stop()
	build := app.Assembly{Dev: dev, DevAddr: devAddr, PageAddr: pageAddr}
	err := c.serve(ctx, app.Options{DataDir: dir, Version: version, Log: logger, Build: build.Build})
	var already *app.AlreadyRunningError
	switch {
	case errors.As(err, &already):
		if already.PID > 0 {
			c.errorf("已有后台实例在运行（pid %d），这次不启动。\n", already.PID)
		} else {
			c.errorf("已有后台实例在运行，这次不启动。\n")
		}
		return 1
	case err != nil:
		logger.Printf("serve: %v", err)
		c.errorf("后台出错退出：%v\n", err)
		return 1
	}
	return 0
}

func openLog(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
}

// waitReady polls ping until the background is running.
func (c *cli) waitReady(dir string) (control.Reply, error) {
	deadline := time.Now().Add(c.startWait)
	for {
		r, err := c.call(dir, control.Request{Op: control.OpPing})
		if err == nil && r.State == control.StateRunning {
			return r, nil
		}
		if err != nil && !errors.Is(err, control.ErrNotRunning) {
			return r, err
		}
		if time.Now().After(deadline) {
			return r, fmt.Errorf("后台没有在 %s 内就绪", c.startWait)
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ensureRunning starts the background through launchd unless it answers.
// It prints what it did and reports whether the background now runs.
func (c *cli) ensureRunning(dir string) bool {
	r, err := c.call(dir, control.Request{Op: control.OpPing})
	switch {
	case err == nil:
		if r.State == control.StateRunning {
			c.printf("后台已在运行（pid %d）。\n", r.PID)
			return true
		}
		if r, err = c.waitReady(dir); err == nil {
			c.printf("后台已在运行（pid %d）。\n", r.PID)
			return true
		}
		c.errorf("%v。运行 agentrelay doctor 查看原因。\n", err)
		return false
	case !errors.Is(err, control.ErrNotRunning):
		c.errorf("连不上后台：%v\n", err)
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_, loaded, err := launchd.Lookup(ctx, c.launchctl, c.uid)
	if err != nil {
		c.errorf("查不到登录项：%v\n", err)
		return false
	}
	switch {
	case loaded:
		if err := launchd.Kickstart(ctx, c.launchctl, c.uid); err != nil {
			c.errorf("启动后台失败：%v\n", err)
			return false
		}
	case !fileExists(c.agentPlist):
		c.errorf("后台还没有添加为后台项目。%s，它会添加并启动后台。\n", appmode.Install())
		return false
	default:
		// Loading the definition starts the background (RunAtLoad).
		if err := launchd.Bootstrap(ctx, c.launchctl, c.uid, c.agentPlist); err != nil {
			c.errorf("launchd 没有加载后台：%v\n"+
				"可能在「系统设置 → 通用 → 登录项」里被关掉了：在「允许在后台」里打开 AgentRelay，然后"+appmode.Open()+"。\n", err)
			return false
		}
	}
	if r, err = c.waitReady(dir); err != nil {
		c.errorf("%v。运行 agentrelay doctor 查看原因。\n", err)
		return false
	}
	c.printf("后台已启动（pid %d）。\n", r.PID)
	return true
}

func (c *cli) cmdStart(args []string) int {
	dir, ok := c.flags("start", args, nil)
	if !ok {
		return 2
	}
	if !c.ensureRunning(dir) {
		return 1
	}
	return 0
}

func (c *cli) cmdStop(args []string) int {
	var now bool
	dir, ok := c.flags("stop", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&now, "now", false, "不等正在做的任务（普通任务和协作任务），马上停：它们会停下")
	})
	if !ok {
		return 2
	}
	if !now {
		if code := c.waitTasks(dir); code != 0 {
			return code
		}
	}
	r, err := c.call(dir, control.Request{Op: control.OpStop})
	switch {
	case errors.Is(err, control.ErrNotRunning):
		c.printf("后台没有在运行。\n")
		return 0
	case err != nil:
		c.errorf("停止失败：%v\n", err)
		return 1
	}
	c.printf("正在停止后台（pid %d），先结束运行中的任务……\n", r.PID)
	deadline := time.Now().Add(c.stopWait)
	for {
		_, err := c.call(dir, control.Request{Op: control.OpPing})
		// The process is gone too, unless it is this one (tests).
		if errors.Is(err, control.ErrNotRunning) && (r.PID == os.Getpid() || syscall.Kill(r.PID, 0) != nil) {
			c.printf("后台已停止。\n")
			return 0
		}
		if time.Now().After(deadline) {
			c.errorf("后台在 %s 内没有停下。运行 agentrelay doctor 查看原因。\n", c.stopWait)
			return 1
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// busyTask is one task a stop would interrupt: key says which task (it
// does not change while the task runs), line is what to print, with how
// long it has run.
type busyTask struct{ key, line string }

// busyTasks are the tasks a stop would interrupt: phone tasks with a round
// being done (not the ones waiting for the owner or queued) and the AI
// team's dispatches under way.
func busyTasks(st *control.Status) []busyTask {
	var out []busyTask
	for _, t := range st.Tasks {
		if t.State == "running" {
			out = append(out, busyTask{fmt.Sprintf("#%d", t.Number),
				fmt.Sprintf("  #%d %s · %s · 正在做（%s）", t.Number, name(channelNames, t.Channel), t.Workspace, time.Since(t.Since).Round(time.Second))})
		}
	}
	for _, t := range st.TeamTasks {
		out = append(out, busyTask{t.Code + " " + t.Member, teamTaskLine(t)})
	}
	return out
}

// stopHint is printed under every list a waiting stop prints.
const stopHint = "Ctrl-C 取消，或用 agentrelay stop --now 立即停（正在做的任务会停下）。"

// waitTasks waits, before a stop, until no task is being done. Whenever
// the tasks change, and every stopRefresh while they do not, it lists them
// (task number and how long each has run) with stopHint; it checks again
// every stopPoll. Ctrl-C gives up without stopping anything (exit 130). 0
// when the stop may go on.
func (c *cli) waitTasks(dir string) int {
	ctx, cancel := c.signals()
	defer cancel()
	shown, waited := "", false
	var at time.Time
	for {
		r, err := c.call(dir, control.Request{Op: control.OpStatus})
		if err != nil || r.Status == nil {
			return 0 // not running, or too old to say: the stop says what it is
		}
		busy := busyTasks(r.Status)
		if len(busy) == 0 {
			if waited {
				c.printf("任务都做完了。\n")
			}
			return 0
		}
		keys, lines := make([]string, len(busy)), make([]string, len(busy))
		for i, b := range busy {
			keys[i], lines[i] = b.key, b.line
		}
		if key := strings.Join(keys, "\n"); key != shown || time.Since(at) >= c.stopRefresh {
			c.printf("还有 %d 件任务在做，等它们做完再停后台：\n%s\n%s\n", len(busy), strings.Join(lines, "\n"), stopHint)
			shown, waited, at = key, true, time.Now()
		}
		select {
		case <-ctx.Done():
			c.errorf("没有停后台，任务照常在做。\n")
			return 130
		case <-time.After(c.stopPoll):
		}
	}
}

func (c *cli) cmdSetup(args []string) int {
	var noOpen bool
	dir, ok := c.flags("setup", args, func(fs *flag.FlagSet) {
		fs.BoolVar(&noOpen, "no-open", false, "只打印引导页地址，不打开浏览器")
	})
	if !ok {
		return 2
	}
	if !c.ensureRunning(dir) {
		return 1
	}
	r, err := c.call(dir, control.Request{Op: control.OpTicket})
	if err != nil {
		c.errorf("拿不到引导页地址：%v\n", err)
		return 1
	}
	c.printf("引导页：%s\n", r.URL)
	if noOpen {
		return 0
	}
	if err := c.open(r.URL); err != nil {
		c.errorf("没能打开浏览器，请把上面的地址复制到浏览器里打开。\n")
	}
	return 0
}

// cmdIDENotify is the Kiro IDE hook: it hands its stdin to the background
// and exits 0 whatever happens, so the IDE is never held up or shown an
// error.
func (c *cli) cmdIDENotify(args []string) int {
	dir, ok := c.flags("ide-notify", args, nil)
	if !ok {
		return 0
	}
	if c.getenv("AGENTRELAY_TASK") != "" {
		// A phone task's own kiro-cli fired the workspace hook: its card
		// already says it is done, and with the owner's sessions shared the
		// background would push it as an IDE session.
		return 0
	}
	data, _ := io.ReadAll(io.LimitReader(c.stdin, control.MaxEvent+1))
	truncated := len(data) > control.MaxEvent
	if truncated {
		data = data[:control.MaxEvent]
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if _, err := control.Call(ctx, app.ControlSocket(dir), control.Request{Op: control.OpIDENotify, Event: data, Truncated: truncated}); err != nil {
		c.errorf("agentrelay ide-notify：%v\n", err)
	}
	return 0
}

var stateNames = map[string]string{
	control.StateStarting: "正在启动",
	control.StateRunning:  "正在运行",
	control.StateStopping: "正在停止",
}

var channelNames, executorNames, pauseReasons = doctor.ChannelNames, doctor.ExecutorNames, doctor.PauseReasons

// intakePausedText is the intake switch turned off (R10.1).
const intakePausedText = "已暂停：新任务和接着做只回一句「已暂停接单」。在引导页「已配置」里打开接单开关，或在私聊里发 /resume 恢复"

// lineStateText is a line's state (doctor.LineStateText).
func lineStateText(state, intake string) string { return doctor.LineStateText(state, intake) }

var taskStates = map[string]string{"running": "正在做", "waiting_approval": "等你确认", "queued": "排队中"}

func name(m map[string]string, k string) string {
	if v, ok := m[k]; ok {
		return v
	}
	return k
}

func (c *cli) cmdStatus(args []string) int {
	dir, ok := c.flags("status", args, nil)
	if !ok {
		return 2
	}
	r, err := c.call(dir, control.Request{Op: control.OpStatus})
	switch {
	case errors.Is(err, control.ErrNotRunning):
		c.printf("后台没有运行。%s。\n", appmode.Start())
		return 3
	case err != nil:
		c.errorf("读不到后台状态：%v\n", err)
		return 1
	}
	st := r.Status
	c.printf("后台：%s（pid %d，版本 %s，已运行 %s）\n", name(stateNames, st.State), st.PID, st.Version, time.Since(st.StartedAt).Round(time.Second))
	c.printf("数据目录：%s\n", st.DataDir)
	c.printf("程序：%s\n", st.Executable)
	if st.DevChat != "" {
		c.printf("模拟渠道：%s（serve --dev，真实的 Lark 和钉钉没有连接）\n", st.DevChat)
	}
	if len(st.Lines) == 0 {
		c.printf("线路：还没有配置。%s 开始配置。\n", appmode.Setup())
	} else {
		if st.Intake == "paused" {
			c.printf("接单：%s\n", intakePausedText)
		}
		c.printf("线路：\n")
		for _, l := range st.Lines {
			line := fmt.Sprintf("  %s → %s：%s", name(channelNames, l.Channel), name(executorNames, l.Executor), lineStateText(l.State, st.Intake))
			if l.PauseReason != "" {
				line += "（" + name(pauseReasons, l.PauseReason) + "）"
			}
			if l.Connection != "" {
				line += "，连接 " + l.Connection
			}
			if l.Login != "" {
				line += "，登录 " + l.Login
			}
			c.printf("%s\n", line)
		}
	}
	if len(st.Tasks) == 0 {
		c.printf("任务：没有正在做、等你确认或排队的任务。\n")
	} else {
		c.printf("任务：\n")
		for _, t := range st.Tasks {
			line := fmt.Sprintf("  #%d %s · %s · %s", t.Number, name(channelNames, t.Channel), t.Workspace, name(taskStates, t.State))
			if !t.Since.IsZero() {
				line += fmt.Sprintf("（%s）", time.Since(t.Since).Round(time.Second))
			}
			if t.Queued > 0 {
				line += fmt.Sprintf("，后面还有 %d 条排队", t.Queued)
			}
			c.printf("%s\n", line)
		}
	}
	if len(st.TeamTasks) == 0 {
		c.printf("协作任务：没有正在执行的。\n")
	} else {
		c.printf("协作任务（AI 团队）：\n")
		for _, t := range st.TeamTasks {
			c.printf("%s\n", teamTaskLine(t))
		}
	}
	for _, n := range st.Notes {
		c.printf("注意：%s\n", n)
	}
	return 0
}

// teamTaskLine is one AI team dispatch under way: task, member, session and
// how long it has run.
func teamTaskLine(t control.TeamTask) string {
	session := t.Session
	if session == "" {
		session = "新的专属会话"
	}
	return fmt.Sprintf("  %s %s · %s（%s）· 会话 %s · 已执行 %s", t.Code, t.Title, t.Member, name(executorNames, t.Tool), session,
		time.Since(t.Since).Round(time.Second))
}
