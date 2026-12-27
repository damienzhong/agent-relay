package kiro

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/proc"
	"agentrelay/internal/redact"
)

// sandboxWait is how long a hook call waits for kiro-cli's first
// sandboxStatus before it is blocked. kiro-cli reports it before the first
// tool call; the wait only covers stdout being read a little late.
const sandboxWait = 3 * time.Second

const msgSandboxUnconfirmed = "这一步没有执行：Kiro 的本地命令沙箱没有确认激活。不要再执行任何操作，现在结束这一轮。"

var effortWarning = regexp.MustCompile(`failed to set effort '[^']*'.*\(offers: ([^)]*)\)`)

// loadSessionFailed is the stderr line of kiro-cli 3.8.2 when --resume-id
// names a session it cannot load (testdata/stderr-resume-missing.txt).
var loadSessionFailed = regexp.MustCompile(`load_session failed`)

// RunReport runs one round's run and also returns what only Kiro reports.
// The checks before the start, in order: the request; the version
// (VersionUnverified); the IDE login sync, when enabled; kiro-cli whoami
// (LoginExpired); the workspace's .kiro (ErrConfigInWorkspace, ErrAgentOverride);
// the agent configuration, sandbox.json and cli.json are written; steering
// and skills are synced; the hook self-check (GuardSelfcheckFailed); the
// agent configuration and sandbox.json still hash as written
// (ConfigCheckFailed). Then kiro-cli runs, registered with the guard.
func (e *Executor) RunReport(ctx context.Context, req executor.Request, cb executor.Callbacks) (Report, error) {
	var rep Report
	if e.Guard == nil || e.KiroHome == "" || !filepath.IsAbs(e.KiroHome) {
		return rep, errors.New("kiro: Guard and an absolute KiroHome are required")
	}
	if err := validate(req); err != nil {
		return rep, err
	}
	if !plainArgs(req) {
		rep.Result = fail(ErrBadRequest, "")
		return rep, nil
	}
	cancelled := func() (Report, error) {
		rep.Result = executor.Result{Outcome: executor.Cancelled}
		return rep, nil
	}
	// Without the sandbox (「和 IDE 一样」 or 完全权限) the folder's hooks and
	// MCP servers run as they do in the owner's IDE; only 严格模式, whose
	// sandbox they would step out of, needs each let run. Such a run also
	// shares the owner's sessions and MCP servers (IDEHome, shared.go).
	open := req.FullAccess || req.Loose
	// 严格模式: the command sandbox reads neither the data directory nor
	// the home; caches and git config go under TMPDIR (executor.SandboxDir).
	req.Env.Sandboxed = !open && req.Env.TmpDir != ""
	if req.Env.Sandboxed {
		if err := executor.PrepareSandbox(ctx, req.Env); err != nil {
			return rep, err
		}
	}
	home, owner := e.KiroHome, filepath.Join(req.Env.Home, ".kiro")
	if open && e.IDEHome != "" {
		home = e.IDEHome
		if err := prepareShared(home, owner); err != nil {
			return rep, err
		}
		carrySession(home, e.KiroHome, realOr(req.Workspace), req.SessionID)
	} else if e.IDEHome != "" {
		carrySession(home, e.IDEHome, realOr(req.Workspace), req.SessionID)
	}
	env := req.KiroEnv(home, e.Guard.Path())
	real, version, err := Resolve(ctx, e.Bin, env)
	switch {
	case ctx.Err() != nil:
		return cancelled()
	case errors.Is(err, os.ErrNotExist):
		rep.Result, rep.Check = fail(ErrNotInstalled, executor.DependencyMissing), "resolve"
		return rep, nil
	case err != nil || !e.verified(version):
		rep.Result, rep.Check = fail(ErrVersionUnverified, executor.VersionUnverified), "version"
		return rep, nil
	}
	if e.AuthSync != nil {
		rep.AuthSyncErr = e.AuthSync(ctx)
	}
	if !whoami(ctx, real, req.Workspace, env) {
		if ctx.Err() != nil {
			return cancelled()
		}
		rep.Result, rep.Check = fail(ErrLoginExpired, executor.LoginExpired), "whoami"
		return rep, nil
	}
	if req.ModelCheck {
		// Before anything touches the session: a model the account cannot
		// use (Claude models without the proxy) would leave a failed turn.
		ids, def, err := e.ListModels(ctx, req.Env)
		switch {
		case ctx.Err() != nil:
			return cancelled()
		case err != nil:
			rep.Result, rep.Check = fail(ErrModelList, ""), "models"
			return rep, nil
		case req.Model != "" && !slices.Contains(ids, req.Model), req.Model == "" && def == "" && len(ids) == 0:
			rep.Result, rep.Check = fail(ErrInvalidModel, ""), "models"
			return rep, nil
		}
	}
	trusted := req.TrustedConfig
	if open {
		trusted = nil
	}
	if code := checkWorkspace(req.Workspace, trusted, !open); code != "" {
		rep.Result, rep.Check = fail(code, ""), "workspace"
		return rep, nil
	}
	sc, err := e.realScope(req, e.Guard.Executable())
	if err != nil {
		return rep, err
	}
	var servers []string
	if open && home != e.KiroHome {
		servers = mcpServers(filepath.Join(owner, "settings", "mcp.json"), filepath.Join(req.Workspace, ".kiro", "settings", "mcp.json"))
	}
	agent, err := sc.agentJSON(open, servers)
	if err != nil {
		if err.Error() == ErrPathUnsupported {
			rep.Result, rep.Check = fail(ErrPathUnsupported, ""), "paths"
			return rep, nil
		}
		return rep, err
	}
	agentFile, err := writeFile(AgentFile(home, req.Task), agent)
	if err != nil {
		return rep, err
	}
	sandboxFile, err := writeFile(SandboxFile(home), sandboxSettings(open))
	if err != nil {
		return rep, err
	}
	if _, err := writeFile(CLIFile(home), cliJSON); err != nil {
		return rep, err
	}
	if open && e.IDEHome != "" {
		// Like the IDE: the owner's steering and skills themselves.
		if err := e.shareContext(req.Env.Home, home, req.Skills); err != nil {
			return rep, err
		}
	} else if rep.SyncNote, err = e.syncContext(req.Env.Home, home, req.Skills); err != nil {
		return rep, err
	}
	hookCmd, err := hookCommandOf(agent)
	if err != nil {
		return rep, err
	}
	if err := selfCheck(ctx, e.Guard, req.Task, hookCmd, req.Workspace, env); err != nil {
		if ctx.Err() != nil {
			return cancelled()
		}
		rep.Result, rep.Check = fail(ErrSelfCheck, executor.GuardSelfcheckFailed), "selfcheck: "+err.Error()
		return rep, nil
	}
	for _, w := range []written{agentFile, sandboxFile} {
		if err := w.check(); err != nil {
			rep.Result, rep.Check = fail(ErrConfigChanged, executor.ConfigCheckFailed), "hash: "+filepath.Base(w.path)
			return rep, nil
		}
	}
	took := false // the IDE's lease was removed for this run
	if home != e.KiroHome && req.SessionID != "" {
		// An IDE session continued in place: free it from the IDE first,
		// and give it its model back afterwards.
		dir := sessionDir(home, req.SessionID)
		said := false
		code, back := takeoverBack(ctx, home, req.SessionID, func() {
			said = true
			if cb.Step != nil {
				cb.Step(executor.Step{Text: "正在从 Kiro IDE 接过这个会话（约半分钟），接过来后在原会话里接着做"})
			}
		})
		if ctx.Err() != nil || code != "" {
			// kiro-cli never ran: the IDE may keep the session.
			if ctx.Err() != nil {
				rep.Result = executor.Result{Outcome: executor.Cancelled}
			} else {
				rep.Result, rep.Check = fail(code, ""), "takeover"
			}
			rep.Result.TookFromIDE = back != nil
			rep.Result.GaveBack = back.give()
			return rep, nil
		}
		took = back != nil
		if said {
			dir = sessionDir(home, req.SessionID)
		}
		if st, ok := readSettings(dir); ok {
			defer restoreSettings(dir, st)
		}
	}
	rep, err = e.launch(ctx, req, cb, real, env, rep)
	rep.Result.TookFromIDE = took
	if home != e.KiroHome && req.SessionID == "" && err == nil {
		// A session made on the phone: the IDE lists it, with the IDE's
		// agent mode.
		restoreSettings(sessionDir(home, rep.Result.SessionID), nil)
	}
	return rep, err
}

// realOr is the real path of p, p itself when it cannot be resolved.
func realOr(p string) string {
	if r, err := filepath.EvalSymlinks(p); err == nil {
		return r
	}
	return p
}

func (e *Executor) syncContext(home, kiroHome string, set *executor.SkillSet) (string, error) {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	pairs := e.contextPairs(home, kiroHome)
	if skills, ok := homeSkills(set); ok {
		files, err := strictSkills(set, skills)
		if err != nil {
			return "", err
		}
		pairs[1].files = files
	}
	return syncContext(pairs)
}

// contextPairs are the owner's steering and skills (SteeringDir and
// SkillsDir, else ~/.kiro's) and their places in kiroHome.
func (e *Executor) contextPairs(home, kiroHome string) []syncPair {
	steering, skills := e.SteeringDir, e.SkillsDir
	if steering == "" {
		steering = filepath.Join(home, ".kiro", "steering")
	}
	if skills == "" {
		skills = filepath.Join(home, ".kiro", "skills")
	}
	return []syncPair{
		{name: "steering", src: steering, dst: filepath.Join(kiroHome, "steering")},
		{name: "skills", src: skills, dst: filepath.Join(kiroHome, "skills")},
	}
}

// shareContext links kiroHome's steering and skills to the owner's (a run
// without the sandbox, like the IDE): every rule and skill, links in them
// followed, with no copy and no size limit. A copy an earlier sync left
// there is AgentRelay's own and is replaced; a source the owner does not
// have leaves none. With the owner's own choice of skills (「技能」), skills
// is a folder of links to those instead.
func (e *Executor) shareContext(home, kiroHome string, set *executor.SkillSet) error {
	e.syncMu.Lock()
	defer e.syncMu.Unlock()
	chosen, ok := homeSkills(set)
	for _, p := range e.contextPairs(home, kiroHome) {
		if p.name == "skills" && ok {
			if err := linkSkills(p.dst, chosen); err != nil {
				return fmt.Errorf("kiro: skills: %w", err)
			}
			continue
		}
		if fi, err := os.Lstat(p.dst); err == nil && fi.IsDir() {
			if err := os.RemoveAll(p.dst); err != nil { // an earlier sync's copy
				return fmt.Errorf("kiro: %s: %w", p.name, err)
			}
		}
		if fi, err := os.Stat(p.src); err != nil || !fi.IsDir() {
			if fi, err := os.Lstat(p.dst); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
				if err := os.Remove(p.dst); err != nil {
					return fmt.Errorf("kiro: %s: %w", p.name, err)
				}
			}
			continue
		}
		if err := ensureLink(p.dst, p.src); err != nil {
			return fmt.Errorf("kiro: %s: %w", p.name, err)
		}
	}
	return nil
}

// launch starts kiro-cli, registers it with the guard, hands it the prompt
// and reads its stream until it ends.
func (e *Executor) launch(ctx context.Context, req executor.Request, cb executor.Callbacks, real string, env []string, rep Report) (Report, error) {
	cmd := exec.Command(real, args(req)...)
	cmd.Dir, cmd.Env = req.Workspace, env
	stdinR, stdinW, err := os.Pipe()
	if err != nil {
		return rep, err
	}
	stdoutR, stdoutW, err := os.Pipe()
	if err != nil {
		stdinR.Close()
		stdinW.Close()
		return rep, err
	}
	stderrR, stderrW, err := os.Pipe()
	if err != nil {
		for _, f := range []*os.File{stdinR, stdinW, stdoutR, stdoutW} {
			f.Close()
		}
		return rep, err
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdinR, stdoutW, stderrW
	g, err := proc.Start(cmd)
	stdinR.Close()
	stdoutW.Close()
	stderrW.Close()
	if err != nil {
		stdinW.Close()
		stdoutR.Close()
		stderrR.Close()
		return rep, err
	}
	stop := func() proc.Exit {
		stdinW.Close()
		return g.Stop(proc.Grace)
	}
	if err := cb.OnStarted(g.Pid(), g.StartedAt()); err != nil {
		stop()
		stdoutR.Close()
		stderrR.Close()
		return rep, err
	}

	st := newStream()
	st.full = req.FullAccess || req.Loose // no sandbox on purpose
	st.session = cb.OnSession
	var paused atomic.Bool
	judge := func(jctx context.Context, ar executor.ActionRequest) executor.Judgement {
		// No tool runs before kiro-cli has reported an active sandbox
		// (with full access the sandbox is off on purpose).
		if !st.full {
			select {
			case <-st.sandboxNow:
			case <-time.After(sandboxWait):
			case <-jctx.Done():
				return executor.Judgement{Verdict: executor.Cancel}
			}
		}
		if !st.sandboxActive() {
			return executor.Judgement{Verdict: executor.Decline, Message: msgSandboxUnconfirmed}
		}
		j := cb.OnJudge(jctx, ar)
		if j.Paused {
			paused.Store(true)
		}
		return j
	}
	unreg, err := e.Guard.Register(guard.Run{
		Task: req.Task, Key: strconv.FormatInt(req.Run, 10),
		Process: guard.Process{PID: g.Pid(), Start: g.StartedAt()},
		Judge:   judge, Context: ctx,
	})
	if err != nil {
		stop()
		stdoutR.Close()
		stderrR.Close()
		return rep, err
	}
	defer unreg()

	// The prompt goes to stdin only now, after the registration.
	go func() {
		io.WriteString(stdinW, req.Prompt)
		stdinW.Close()
	}()

	aborts := make(chan abort, 1)
	stdoutDone := make(chan struct{})
	go func() {
		defer close(stdoutDone)
		readLines(stdoutR, func(line []byte) {
			cb.OnOutput()
			if a := st.line(line, func(s string) { cb.OnStep(executor.Step{Text: s}) }); a != "" {
				select {
				case aborts <- a:
				default:
				}
			}
		})
		stdoutR.Close()
	}()
	var stderrMu sync.Mutex
	var offers []string
	loadFailed := false
	stderrDone := make(chan struct{})
	go func() {
		defer close(stderrDone)
		readLines(stderrR, func(line []byte) {
			if m := effortWarning.FindSubmatch(line); m != nil {
				stderrMu.Lock()
				offers = splitOffers(string(m[1]))
				stderrMu.Unlock()
			}
			if loadSessionFailed.Match(line) {
				stderrMu.Lock()
				loadFailed = true
				stderrMu.Unlock()
			}
		})
		stderrR.Close()
	}()

	var exit proc.Exit
	var aborted abort
	cancelled := false
	select {
	case <-g.Exited():
		exit = g.Wait()
	case <-ctx.Done():
		cancelled = true
		exit = stop()
	case aborted = <-aborts:
		exit = stop()
	}
	<-stdoutDone
	<-stderrDone
	stderrMu.Lock()
	rep.EffortOffers = offers
	resumeLost := loadFailed
	stderrMu.Unlock()

	res := executor.Result{SessionID: st.sessionID, Reply: st.reply(), Test: st.test, Credits: st.credits}
	if st.ctxPct != nil {
		res.ContextPct, res.ContextKnown = *st.ctxPct, true
	}
	switch {
	case !exit.Clean():
		res.Outcome = executor.Interrupted
	case aborted != "":
		res.Outcome, res.ErrorCode, res.NeedsOwner = executor.Failed, string(aborted), executor.ConfigCheckFailed
	case cancelled:
		res.Outcome = executor.Cancelled
	case st.failed != nil:
		res.Outcome, res.ErrorCode = executor.Failed, errorCode(st.failed)
		if res.ErrorCode == ErrKiro {
			res.ErrorDetail = errorDetail(st.failed)
		}
		if st.failed.Stage == "auth" {
			res.NeedsOwner = executor.LoginExpired
		}
		if resumeFailed(st.failed, req.SessionID, resumeLost) {
			res.ErrorCode = ErrResumeFailed
		}
	case st.finished == nil || st.finished.Status != "success":
		res.Outcome, res.ErrorCode = executor.Failed, ErrNoResult
	case !st.sandboxActive():
		// It finished without ever reporting the sandbox: the guard
		// blocked every tool, but this kiro-cli is not what was verified.
		res.Outcome, res.ErrorCode, res.NeedsOwner = executor.Failed, ErrSandboxInactive, executor.ConfigCheckFailed
	case paused.Load():
		res.Outcome = executor.PausedForApproval
	default:
		res.Outcome = executor.Succeeded
	}
	rep.Result = res
	return rep, nil
}

// errorCode maps runError (P41 and the recorded InvalidModelError).
func errorCode(e *runError) string {
	switch {
	case e.Stage == "auth":
		return ErrLoginExpired
	case e.ErrorType == "InvalidModelError":
		return ErrInvalidModel
	case e.ErrorType == "SessionHeldElsewhereError":
		return ErrSessionInIDE
	case e.ErrorType == "ServerConnectionResetError":
		return ErrConnectionReset
	case strings.Contains(strings.ToLower(e.Message), "limit for overages"):
		// kiro-cli 3.10: "Internal error (code -32603): Encountered an error
		// in the response stream: You have reached the limit for overages."
		return ErrQuotaExhausted
	default:
		return ErrKiro
	}
}

// errorDetail is an unknown runError as the owner may see it: its type
// and message on one line, credentials screened, at most 200 characters.
func errorDetail(e *runError) string {
	msg := strings.Join(strings.Fields(redact.Screen(e.Message)), " ")
	if r := []rune(msg); len(r) > 200 {
		msg = string(r[:200]) + "…"
	}
	switch {
	case e.ErrorType != "" && msg != "":
		return e.ErrorType + "：" + msg
	case e.ErrorType != "":
		return e.ErrorType
	}
	return msg
}

// resumeFailed reports a run that could not load the --resume-id session.
// kiro-cli 3.8.2 (testdata/stream-resume-missing.jsonl) ends such a run
// before any turn with runError stage "init", message "Session '<id>' not
// found", and "ACP load_session failed" on stderr.
func resumeFailed(e *runError, session string, loadFailed bool) bool {
	return session != "" && e.Stage == "init" && (loadFailed || strings.Contains(e.Message, session))
}

func splitOffers(s string) []string {
	var out []string
	for _, v := range strings.Split(s, ",") {
		if v = strings.TrimSpace(v); v != "" {
			out = append(out, v)
		}
	}
	return out
}

// readLines calls fn for every line of r. Lines longer than MaxLine are
// reported as an empty line (it still counts as output) and skipped.
func readLines(r io.Reader, fn func([]byte)) {
	br := bufio.NewReaderSize(r, 64<<10)
	var line []byte
	tooLong := false
	for {
		chunk, isPrefix, err := br.ReadLine()
		if len(chunk) > 0 || isPrefix || err == nil {
			if !tooLong {
				if len(line)+len(chunk) > MaxLine {
					tooLong, line = true, line[:0]
				} else {
					line = append(line, chunk...)
				}
			}
			if !isPrefix {
				if tooLong {
					fn(nil)
				} else {
					fn(line)
				}
				line, tooLong = line[:0], false
			}
		}
		if err != nil {
			return
		}
	}
}
