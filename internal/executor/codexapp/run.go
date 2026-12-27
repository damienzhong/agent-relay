package codexapp

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

var (
	setupTimeout     = 2 * time.Minute  // initialize, config/read, account/read, thread/*, turn/start
	interruptTimeout = 15 * time.Second // turn/interrupt, then as long again for turn/completed
	exitWait         = 10 * time.Second // after stdin is closed, before SIGTERM
	judgeWait        = 10 * time.Second // for the judge loop once the process is gone
)

// run is one Run call.
type run struct {
	e       *Executor
	req     executor.Request
	cb      executor.Callbacks
	l       layout
	entries []Entry

	g         *proc.Group
	stdin     *os.File
	processes int
	c         *conn
	stderr    *tail

	q           *approvals
	judgeCtx    context.Context
	stopJudging context.CancelFunc
	judging     sync.WaitGroup

	turnDone chan struct{}
	turnOnce sync.Once

	mu          sync.Mutex
	started     bool
	threadID    string
	turnID      string
	status      string
	turnErr     *turnError
	reply       string
	test        *executor.TestResult
	asked       map[string]bool
	changes     map[string][]fileChange
	undelivered []string
}

// Run implements executor.Executor.
func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	l, err := newLayout(req)
	if err != nil {
		return executor.Result{}, err
	}
	// cmd.Dir follows symbolic links, and Codex makes the process's working
	// directory writable, so the workspace must already be a real path.
	if real, err := filepath.EvalSymlinks(l.workspace); err != nil || real != l.workspace {
		return executor.Result{}, fmt.Errorf("codexapp: workspace %s is missing or not a real path", l.workspace)
	}
	// app-server reads a localImage itself, outside the sandbox: only the
	// task's inbox may be named.
	for _, img := range req.Images {
		if l.inbox == "" || filepath.Clean(img) != img || !strings.HasPrefix(img, l.inbox+"/") {
			return executor.Result{}, fmt.Errorf("codexapp: image %q is not in the task's inbox", img)
		}
	}
	entries := l.entries()
	seen := map[string]bool{}
	for _, en := range entries {
		if seen[en.Path] {
			return executor.Result{}, fmt.Errorf("codexapp: %s appears twice in the permission profile", en.Path)
		}
		seen[en.Path] = true
	}

	bin, version, err := Resolve(e.Bin)
	if err != nil {
		e.logf("codexapp: %v", err)
		return owner(executor.DependencyMissing, CodeCodexMissing), nil
	}
	if !Accepts(version) {
		e.logf("codexapp: codex-cli %s is not accepted (%s or newer is)", version, MinVersion)
		return owner(executor.VersionUnverified, CodeVersion), nil
	}

	jctx, stop := context.WithCancel(context.Background())
	defer stop()
	r := &run{
		e: e, req: req, cb: cb, l: l, entries: entries,
		q: newApprovals(), judgeCtx: jctx, stopJudging: stop,
		turnDone: make(chan struct{}),
		asked:    map[string]bool{}, changes: map[string][]fileChange{},
	}
	return r.run(ctx, bin)
}

func owner(reason executor.OwnerReason, code string) executor.Result {
	return executor.Result{Outcome: executor.Failed, NeedsOwner: reason, ErrorCode: code}
}

func failed(code string) executor.Result {
	return executor.Result{Outcome: executor.Failed, ErrorCode: code}
}

func (r *run) run(ctx context.Context, bin string) (executor.Result, error) {
	// Start app-server and check the effective configuration. A cached MCP
	// name that is no longer configured stops app-server from starting, so
	// a failed start is retried once without names; MCP servers that are
	// not turned off yet get one restart with their names added.
	mcp := r.e.knownMCP()
	retried := false
	var check configCheck
	for attempt := 1; ; attempt++ {
		var err error
		check, err = r.open(ctx, bin, mcp)
		if ctx.Err() != nil {
			return r.cancelledBeforeStart(), nil
		}
		if err != nil {
			r.e.logf("codexapp: app-server start: %v; stderr: %s", err, r.stderrText())
			r.closeProcess()
			if len(mcp) > 0 && !retried {
				retried, mcp = true, nil
				r.e.setMCP(nil)
				continue
			}
			return owner(executor.ConfigCheckFailed, CodeStart), nil
		}
		if len(missing(check.Enabled, mcp)) > 0 && attempt < 3 {
			if bad := invalidNames(check.MCP); len(bad) > 0 {
				r.e.logf("codexapp: MCP servers %q cannot be turned off with --config", bad)
				r.closeProcess()
				return owner(executor.ConfigCheckFailed, CodeConfig), nil
			}
			mcp = check.MCP
			r.e.setMCP(mcp)
			r.closeProcess()
			continue
		}
		break
	}
	for _, name := range check.Enabled {
		check.Mismatches = append(check.Mismatches, "mcp_servers."+name+".enabled")
	}
	if len(check.Mismatches) > 0 {
		r.e.logf("codexapp: config/read differs from the overrides: %s", strings.Join(check.Mismatches, ", "))
		r.closeProcess()
		return owner(executor.ConfigCheckFailed, CodeConfig), nil
	}

	raw, err := r.c.call(ctx, "account/read", map[string]any{"refreshToken": false}, setupTimeout)
	if err != nil {
		return r.failBeforeStart(ctx, CodeProtocol, err)
	}
	var account struct {
		Account json.RawMessage `json:"account"`
	}
	if json.Unmarshal(raw, &account) != nil || len(account.Account) == 0 || string(account.Account) == "null" {
		r.closeProcess()
		return owner(executor.LoginExpired, CodeNotLoggedIn), nil
	}

	extra := [][]executor.Skill{r.req.Skills.Extra()}
	if r.req.Skills != nil {
		for _, p := range r.req.Skills.Plugins {
			extra = append(extra, p.Skills)
		}
	}
	extra = slices.DeleteFunc(extra, func(l []executor.Skill) bool { return len(l) == 0 })
	if len(extra) > 0 {
		// Skills from outside Codex's own folders: folders of links for this
		// process, one per plugin (two may have a skill of one name; Codex
		// finds the plugin's name by the real folder). Codex goes on without
		// them when it cannot take it.
		var roots []string
		var err error
		for _, list := range extra {
			var dir string
			if dir, err = executor.LinkSkills(r.l.tmp, "", list); err != nil {
				break
			}
			defer os.RemoveAll(dir)
			roots = append(roots, dir)
		}
		if err == nil {
			_, err = r.c.call(ctx, "skills/extraRoots/set", map[string]any{"extraRoots": roots}, setupTimeout)
		}
		if ctx.Err() != nil {
			return r.cancelledBeforeStart(), nil
		}
		if err != nil {
			r.e.logf("codexapp: skills from %d folders not added: %v", len(extra), err)
		}
	}

	if err := r.cb.OnStarted(r.g.Pid(), r.g.StartedAt()); err != nil {
		r.closeProcess()
		return executor.Result{}, err
	}
	r.mu.Lock()
	r.started = true
	r.mu.Unlock()
	r.judging.Add(1)
	go r.judgeLoop()

	if code, err := r.startThread(ctx); err != nil {
		if ctx.Err() != nil {
			return r.end(ctx, endCancelled), nil
		}
		r.e.logf("codexapp: %v", err)
		res := r.end(ctx, endFailed)
		if res.Outcome == executor.Failed {
			res.ErrorCode = code
			if code == CodeSandbox {
				res.NeedsOwner = executor.ConfigCheckFailed
			}
		}
		return res, nil
	}

	input := []map[string]any{{"type": "text", "text": r.req.Prompt, "text_elements": []any{}}}
	for _, img := range r.req.Images {
		input = append(input, map[string]any{"type": "localImage", "path": img})
	}
	params := map[string]any{"threadId": r.threadID, "input": input}
	model, effort := r.modelOf(ctx, check)
	if model != "" {
		params["model"] = model
	}
	if effort != "" {
		params["effort"] = effort
	}
	// Not cut short by ctx: once the turn exists its ID is needed to
	// interrupt it.
	raw, err = r.c.call(context.Background(), "turn/start", params, setupTimeout)
	if err != nil {
		if ctx.Err() != nil {
			return r.end(ctx, endCancelled), nil
		}
		r.e.logf("codexapp: %v", err)
		res := r.end(ctx, endFailed)
		if res.Outcome == executor.Failed {
			res.ErrorCode = CodeProtocol
		}
		return res, nil
	}
	var turn struct {
		Turn struct {
			ID string `json:"id"`
		} `json:"turn"`
	}
	_ = json.Unmarshal(raw, &turn)
	r.mu.Lock()
	r.turnID = turn.Turn.ID
	r.mu.Unlock()
	if ctx.Err() != nil {
		return r.end(ctx, endCancelled), nil
	}

	select {
	case <-r.turnDone:
		return r.end(ctx, endCompleted), nil
	case <-ctx.Done():
		return r.end(ctx, endCancelled), nil
	case err := <-r.c.fatal:
		r.e.logf("codexapp: %v", err)
		return r.end(ctx, endProtocol), nil
	case <-r.c.done:
		select {
		case <-r.turnDone: // turn/completed was the last line read
			return r.end(ctx, endCompleted), nil
		default:
		}
		return r.end(ctx, endExited), nil
	}
}

// open starts one app-server process, initializes it and reads its
// effective configuration.
func (r *run) open(ctx context.Context, bin string, mcp []string) (configCheck, error) {
	if err := r.startProcess(bin, mcp); err != nil {
		return configCheck{}, err
	}
	_, err := r.c.call(ctx, "initialize", map[string]any{
		"clientInfo":   map[string]any{"name": "agentrelay", "title": "AgentRelay", "version": "1"},
		"capabilities": map[string]any{"experimentalApi": false, "requestAttestation": false},
	}, setupTimeout)
	if err != nil {
		return configCheck{}, err
	}
	if err := r.c.notify("initialized"); err != nil {
		return configCheck{}, err
	}
	raw, err := r.c.call(ctx, "config/read", map[string]any{"includeLayers": true, "cwd": r.l.workspace}, setupTimeout)
	if err != nil {
		return configCheck{}, err
	}
	return checkConfig(raw, r.entries)
}

// startThread starts the task's thread, or resumes it, and checks its
// sandbox. Neither request carries sandbox: it would override the
// permission profile (verification/task-1-v3.md). Under 完全权限 both
// carry sandbox danger-full-access for exactly that reason.
func (r *run) startThread(ctx context.Context) (string, error) {
	resume := r.req.SessionID != ""
	method := "thread/start"
	params := map[string]any{
		"cwd": r.l.workspace, "approvalPolicy": "untrusted", "approvalsReviewer": "user",
		"developerInstructions": instructions(r.req.Skills),
	}
	if r.l.full {
		params["sandbox"] = "danger-full-access"
	}
	if resume {
		method = "thread/resume"
		params["threadId"] = r.req.SessionID
		params["excludeTurns"] = true
	} else {
		params["ephemeral"] = false
		params["serviceName"] = "agentrelay"
	}
	raw, err := r.c.call(ctx, method, params, setupTimeout)
	if err != nil {
		if resume {
			return CodeResume, err
		}
		return CodeProtocol, err
	}
	var ts threadStarted
	if err := json.Unmarshal(raw, &ts); err != nil || ts.Thread.ID == "" {
		return CodeProtocol, fmt.Errorf("codexapp: %s: no thread in the response", method)
	}
	if bad := checkSandbox(ts, r.l); len(bad) > 0 {
		if !resume {
			_, _ = r.c.call(ctx, "thread/delete", map[string]any{"threadId": ts.Thread.ID}, setupTimeout)
		}
		return CodeSandbox, fmt.Errorf("codexapp: %s sandbox differs from the profile: %s", method, strings.Join(bad, ", "))
	}
	r.mu.Lock()
	r.threadID = ts.Thread.ID
	r.mu.Unlock()
	r.cb.OnSession(ts.Thread.ID)
	return "", nil
}

// missing returns the names not in have.
func missing(names, have []string) []string {
	in := map[string]bool{}
	for _, n := range have {
		in[n] = true
	}
	var out []string
	for _, n := range names {
		if !in[n] {
			out = append(out, n)
		}
	}
	return out
}

func invalidNames(names []string) []string {
	var bad []string
	for _, n := range names {
		if !mcpName.MatchString(n) {
			bad = append(bad, n)
		}
	}
	return bad
}

// failBeforeStart ends a run whose process is up but was never handed to
// the scheduler.
func (r *run) failBeforeStart(ctx context.Context, code string, err error) (executor.Result, error) {
	r.closeProcess()
	if ctx.Err() != nil {
		return r.cancelledBeforeStart(), nil
	}
	r.e.logf("codexapp: %v", err)
	return failed(code), nil
}

func (r *run) cancelledBeforeStart() executor.Result {
	exit := r.closeProcess()
	if !exit.Clean() {
		return executor.Result{Outcome: executor.Interrupted}
	}
	return executor.Result{Outcome: executor.Cancelled}
}

type endCause int

const (
	endCompleted endCause = iota
	endCancelled
	endFailed
	endProtocol
	endExited
)

// end finishes a started run and builds its result. When the turn is still
// active it is interrupted first (turn/interrupt, then turn/completed);
// then stdin is closed, the process ended and every recorded descendant
// reaped.
func (r *run) end(ctx context.Context, cause endCause) executor.Result {
	// Pending and queued requests are answered first (cancel), so the
	// interrupt does not race their replies.
	r.stopJudging()
	r.q.close()
	r.waitJudging()
	if cause != endCompleted && cause != endExited {
		r.interrupt()
	}
	exit := r.closeProcess()

	r.mu.Lock()
	defer r.mu.Unlock()
	res := executor.Result{SessionID: r.threadID, Reply: r.reply, Test: r.test}
	res.Undelivered = append(res.Undelivered, r.undelivered...)
	switch {
	case !exit.Clean():
		res.Outcome = executor.Interrupted
	case ctx.Err() != nil:
		res.Outcome = executor.Cancelled
	case cause == endCompleted:
		switch r.status {
		case "completed":
			res.Outcome = executor.Succeeded
		case "interrupted":
			res.Outcome, res.ErrorCode = executor.Failed, CodeTurnInterrupted
		default:
			res.Outcome, res.ErrorCode = executor.Failed, CodeTurnFailed
			switch {
			case unauthorized(r.turnErr):
				res.NeedsOwner, res.ErrorCode = executor.LoginExpired, CodeUnauthorized
			case errorKind(r.turnErr) == "usageLimitExceeded":
				res.ErrorCode = CodeUsageLimit
			case errorKind(r.turnErr) == "modelNotFound":
				res.ErrorCode = CodeModel
			}
		}
	case cause == endProtocol:
		res.Outcome, res.ErrorCode = executor.Failed, CodeProtocol
	case cause == endExited:
		res.Outcome, res.ErrorCode = executor.Failed, CodeExited
	default:
		res.Outcome = executor.Failed
	}
	return res
}

// interrupt stops an active turn and waits for it to complete.
func (r *run) interrupt() {
	r.mu.Lock()
	thread, turn := r.threadID, r.turnID
	r.mu.Unlock()
	if thread == "" || turn == "" {
		return
	}
	select {
	case <-r.turnDone:
		return
	default:
	}
	ctx, cancel := context.WithTimeout(context.Background(), interruptTimeout)
	defer cancel()
	if _, err := r.c.call(ctx, "turn/interrupt", map[string]any{"threadId": thread, "turnId": turn}, interruptTimeout); err != nil {
		r.e.logf("codexapp: %v", err)
	}
	select {
	case <-r.turnDone:
	case <-r.c.done:
	case <-time.After(interruptTimeout):
		r.e.logf("codexapp: no turn/completed after turn/interrupt")
	}
}

func (r *run) waitJudging() {
	done := make(chan struct{})
	go func() {
		r.judging.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(judgeWait):
		r.e.logf("codexapp: Judge did not return after the run ended")
	}
}

func (r *run) step(text string) {
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if started {
		r.cb.OnStep(executor.Step{Text: text})
	}
}

func (r *run) output() {
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	if started {
		r.cb.OnOutput()
	}
}
