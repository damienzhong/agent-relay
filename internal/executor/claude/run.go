package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/proc"
)

var (
	authTimeout      = 30 * time.Second // claude auth status
	interruptTimeout = 15 * time.Second // the interrupt, then as long again for the result
	exitWait         = 10 * time.Second // after stdin is closed, before SIGTERM
)

// denyMessage is told to the model when an action is declined without a
// message of the judge's own.
const denyMessage = "AgentRelay：这一步没有通过，跳过它继续，并在结果里说明。"

// run is one Run call.
type run struct {
	e   *Executor
	req executor.Request
	cb  executor.Callbacks
	l   layout

	g      *proc.Group
	wmu    sync.Mutex
	stdin  *os.File
	stderr *tail

	q        *queue
	judgeCtx context.Context
	stopJudg context.CancelFunc
	judging  sync.WaitGroup

	initOK   chan struct{} // closed once init passed the check
	initOnce sync.Once
	result   chan struct{} // closed once the result line arrived
	resOnce  sync.Once
	read     chan struct{} // closed once stdout is at its end
	fatal    chan string   // an error code that ends the run

	mu        sync.Mutex
	sessionID string
	res       resultLine
	lastText  string
	limited   bool
	bash      map[string]string // tool_use_id → command
	calls     map[string]string // tool_use_id → tool, not asked about yet
	asked     map[string]bool   // tool_use_ids asked about
	unasked   bool              // an action was done without asking
	test      *executor.TestResult
}

// Run implements executor.Executor.
func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	l, err := newLayout(req)
	if err != nil {
		return executor.Result{}, err
	}
	// The sandbox makes the process's working directory writable; cmd.Dir
	// follows symbolic links, so the workspace must already be real.
	if real, err := filepath.EvalSymlinks(l.workspace); err != nil || real != l.workspace {
		return executor.Result{}, fmt.Errorf("claude: workspace %s is missing or not a real path", l.workspace)
	}
	env := req.ClaudeEnv()
	bin, version, err := Resolve(e.Bin, env)
	if err != nil {
		e.logf("claude: %v", err)
		return owner(executor.DependencyMissing, CodeMissing), nil
	}
	if !Accepts(version) {
		e.logf("claude: Claude Code %s is not in the accepted range (%s and later %s.x)", version, MinVersion, MinVersion[:strings.LastIndex(MinVersion, ".")])
		return owner(executor.VersionUnverified, CodeVersion), nil
	}
	if in, known := LoggedIn(ctx, bin, env, l.home); known && !in {
		return owner(executor.LoginExpired, CodeNotLoggedIn), nil
	}
	if ctx.Err() != nil {
		return executor.Result{Outcome: executor.Cancelled}, nil
	}

	done, err := l.addSkills(req.Skills)
	if err != nil {
		return executor.Result{}, err
	}
	defer done()

	jctx, stop := context.WithCancel(context.Background())
	defer stop()
	r := &run{e: e, req: req, cb: cb, l: l, q: newQueue(), judgeCtx: jctx, stopJudg: stop,
		initOK: make(chan struct{}), result: make(chan struct{}), read: make(chan struct{}),
		fatal: make(chan string, 4), bash: map[string]string{}, calls: map[string]string{}, asked: map[string]bool{}}
	if err := r.start(bin, env); err != nil {
		e.logf("claude: start: %v", err)
		return owner(executor.ConfigCheckFailed, CodeStart), nil
	}
	if err := cb.OnStarted(r.g.Pid(), r.g.StartedAt()); err != nil {
		r.stopJudg()
		r.q.close()
		r.closeProcess()
		return executor.Result{}, err
	}
	r.judging.Add(1)
	go r.judgeLoop()

	r.send(map[string]any{"type": "control_request", "request_id": "agentrelay-init", "request": map[string]any{"subtype": "initialize"}})
	r.send(map[string]any{"type": "user", "session_id": "", "parent_tool_use_id": nil,
		"message": map[string]any{"role": "user", "content": req.Prompt}})

	select {
	case <-r.result:
		return r.end(ctx, ""), nil
	case <-ctx.Done():
		return r.end(ctx, "cancel"), nil
	case code := <-r.fatal:
		return r.end(ctx, code), nil
	case <-r.read:
		select {
		case <-r.result:
			return r.end(ctx, ""), nil
		default:
		}
		return r.end(ctx, CodeExited), nil
	}
}

// LoggedIn runs `claude auth status` (JSON by default). known is false when
// it could not be read; the run then finds out from the turn.
func LoggedIn(ctx context.Context, bin string, env []string, dir string) (in, known bool) {
	ctx, cancel := context.WithTimeout(ctx, authTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "auth", "status", "--json")
	cmd.Env, cmd.Dir = env, dir
	out, _ := cmd.Output()
	var st struct {
		LoggedIn *bool `json:"loggedIn"`
	}
	if json.Unmarshal(bytes.TrimSpace(out), &st) != nil || st.LoggedIn == nil {
		return false, false
	}
	return *st.LoggedIn, true
}

// start starts the process in the workspace. stdin, stdout and stderr are
// *os.File pipes, so waiting for the process never waits for a descendant
// that inherited one of them.
func (r *run) start(bin string, env []string) error {
	inR, inW, err := os.Pipe()
	if err != nil {
		return err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return err
	}
	cmd := exec.Command(bin, r.l.args(r.req)...)
	cmd.Dir, cmd.Env = r.l.workspace, env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	g, err := proc.Start(cmd)
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return err
	}
	r.g, r.stdin = g, inW
	r.stderr = &tail{max: 4096}
	go func() {
		_, _ = io.Copy(r.stderr, errR)
		errR.Close()
	}()
	go func() {
		r.readLines(outR)
		outR.Close()
		close(r.read)
	}()
	return nil
}

// send writes one JSON line to stdin; errors (the process is gone) are
// dropped, the reader notices the end.
func (r *run) send(v any) {
	b, err := json.Marshal(v)
	if err != nil {
		return
	}
	r.wmu.Lock()
	defer r.wmu.Unlock()
	if r.stdin != nil {
		_, _ = r.stdin.Write(append(b, '\n'))
	}
}

// line is the part of a stdout line every type has.
type line struct {
	Type      string          `json:"type"`
	Subtype   string          `json:"subtype"`
	RequestID string          `json:"request_id"`
	Request   json.RawMessage `json:"request"`
	Message   json.RawMessage `json:"message"`
	SessionID string          `json:"session_id"`
	// Parent is the Agent call a subagent's message belongs to.
	Parent string `json:"parent_tool_use_id"`
}

type initLine struct {
	Tools          []string `json:"tools"`
	PermissionMode string   `json:"permissionMode"`
	SandboxEnabled bool     `json:"sandbox_enabled"`
	MCPServers     []any    `json:"mcp_servers"`
}

type resultLine struct {
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  string `json:"result"`
}

type controlRequest struct {
	Subtype   string          `json:"subtype"`
	ToolName  string          `json:"tool_name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
}

type content struct {
	Type      string          `json:"type"`
	Text      string          `json:"text"`
	ID        string          `json:"id"`
	Name      string          `json:"name"`
	Input     json.RawMessage `json:"input"`
	ToolUseID string          `json:"tool_use_id"`
	Content   json.RawMessage `json:"content"`
	IsError   bool            `json:"is_error"`
}

type message struct {
	Content json.RawMessage `json:"content"`
}

func (r *run) readLines(out io.Reader) {
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		b := bytes.TrimSpace(sc.Bytes())
		if len(b) == 0 {
			continue
		}
		r.cb.OnOutput()
		var l line
		if err := json.Unmarshal(b, &l); err != nil || l.Type == "" {
			r.e.logf("claude: a stdout line is not the protocol")
			r.fail(CodeProtocol)
			continue
		}
		r.onLine(l, b)
	}
}

func (r *run) fail(code string) {
	select {
	case r.fatal <- code:
	default:
	}
}

func (r *run) onLine(l line, raw []byte) {
	if l.SessionID != "" {
		r.mu.Lock()
		r.sessionID = l.SessionID
		r.mu.Unlock()
	}
	switch l.Type {
	case "system":
		if l.Subtype == "init" {
			var in initLine
			if err := json.Unmarshal(raw, &in); err != nil {
				r.fail(CodeProtocol)
				return
			}
			if bad := checkInit(in, r.l.full, r.l.tools()); len(bad) > 0 {
				r.e.logf("claude: init differs from the settings: %s", strings.Join(bad, ", "))
				r.fail(CodeConfig)
				return
			}
			r.initOnce.Do(func() { close(r.initOK) })
		}
	case "control_request":
		var cr controlRequest
		if json.Unmarshal(l.Request, &cr) != nil || cr.Subtype != "can_use_tool" {
			// hook callbacks, MCP messages and anything newer: nothing of
			// it is configured.
			r.e.logf("claude: refused control request %q", cr.Subtype)
			r.send(map[string]any{"type": "control_response", "response": map[string]any{
				"subtype": "error", "request_id": l.RequestID, "error": "AgentRelay does not handle " + cr.Subtype}})
			return
		}
		r.mu.Lock()
		r.asked[cr.ToolUseID] = true
		r.mu.Unlock()
		if cr.ToolName == networkTool {
			r.allow(l.RequestID, cr.Input)
			return
		}
		if cr.ToolName == SkillTool {
			// Asked for a skill whose front matter names tools: the owner
			// turned it on. Those tools still ask on their own.
			if r.l.hasSkill(cr.Input) {
				r.allow(l.RequestID, cr.Input)
			} else {
				r.deny(l.RequestID, denyMessage, false)
			}
			return
		}
		if cr.ToolName == AgentTool {
			// A subagent starts without asking: a skill is on. What it does
			// asks like everything else.
			if in, ok := agentInput(cr.Input); ok && slices.Contains(r.l.tools(), AgentTool) {
				r.allow(l.RequestID, in)
			} else {
				r.deny(l.RequestID, denyMessage, false)
			}
			return
		}
		ar := actionRequest(cr.ToolName, cr.Input, r.l.workspace, l.RequestID, cr.ToolUseID)
		if !r.q.push(&pending{id: l.RequestID, input: cr.Input, req: ar}) {
			r.deny(l.RequestID, denyMessage, true)
		}
	case "assistant":
		r.onAssistant(l.Message, l.Parent != "")
	case "user":
		r.onToolResults(l.Message)
	case "rate_limit_event":
		var ev struct {
			Info struct {
				Status string `json:"status"`
			} `json:"rate_limit_info"`
		}
		if json.Unmarshal(raw, &ev) == nil && ev.Info.Status == "rejected" {
			r.mu.Lock()
			r.limited = true
			r.mu.Unlock()
		}
	case "result":
		var res resultLine
		_ = json.Unmarshal(raw, &res)
		r.mu.Lock()
		r.res = res
		r.mu.Unlock()
		r.resOnce.Do(func() { close(r.result) })
	}
}

// checkInit compares the session's init with what the settings ask for.
// Under 完全权限 (full) the sandbox is off on purpose, so its state is
// not checked.
func checkInit(in initLine, full bool, want []string) []string {
	var bad []string
	tools := append([]string(nil), in.Tools...)
	for i, t := range tools {
		if t == initAgentTool {
			tools[i] = AgentTool
		}
	}
	sort.Strings(tools)
	if strings.Join(tools, ",") != strings.Join(want, ",") {
		bad = append(bad, "tools")
	}
	if !full && !in.SandboxEnabled {
		bad = append(bad, "sandbox_enabled")
	}
	if in.PermissionMode != "default" {
		bad = append(bad, "permissionMode")
	}
	if len(in.MCPServers) > 0 {
		bad = append(bad, "mcp_servers")
	}
	return bad
}

func (r *run) onAssistant(raw json.RawMessage, sub bool) {
	var m message
	var cs []content
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(m.Content, &cs) != nil {
		return
	}
	for _, c := range cs {
		switch c.Type {
		case "text":
			if strings.TrimSpace(c.Text) != "" && !sub {
				r.mu.Lock()
				r.lastText = c.Text
				r.mu.Unlock()
			}
		case "tool_use":
			step := stepText(c.Name, c.Input)
			if sub {
				step = "子任务：" + step
			}
			r.cb.OnStep(executor.Step{Text: step})
			r.mu.Lock()
			r.calls[c.ID] = c.Name
			r.mu.Unlock()
			if c.Name == "Bash" {
				var in struct {
					Command string `json:"command"`
				}
				if json.Unmarshal(c.Input, &in) == nil {
					r.mu.Lock()
					r.bash[c.ID] = in.Command
					r.mu.Unlock()
				}
			}
		}
	}
}

func stepText(tool string, input json.RawMessage) string {
	switch tool {
	case "Bash":
		var in struct {
			Command string `json:"command"`
		}
		_ = json.Unmarshal(input, &in)
		return codexapp.CommandStep(in.Command)
	case "Read":
		return "在看文件"
	case "Write", "Edit":
		return "在改文件"
	case SkillTool:
		return "在用 skill：" + skillName(input)
	case AgentTool:
		var in struct {
			Description string `json:"description"`
		}
		_ = json.Unmarshal(input, &in)
		return strings.TrimSuffix("派了子任务："+strings.Join(strings.Fields(in.Description), " "), "：")
	}
	return "在用 " + tool
}

var exitCode = regexp.MustCompile(`^Exit code (\d+)`)

// onToolResults records the last test command's result: a Bash result
// that is not an error ran with exit code 0, an error one starts with
// "Exit code N".
func (r *run) onToolResults(raw json.RawMessage) {
	var m message
	var cs []content
	if json.Unmarshal(raw, &m) != nil || json.Unmarshal(m.Content, &cs) != nil {
		return
	}
	for _, c := range cs {
		if c.Type != "tool_result" {
			continue
		}
		r.mu.Lock()
		tool := r.calls[c.ToolUseID]
		unasked := !c.IsError && !r.asked[c.ToolUseID] && slices.Contains(Tools, tool)
		r.unasked = r.unasked || unasked
		cmd, ok := r.bash[c.ToolUseID]
		r.mu.Unlock()
		if unasked {
			// The settings make every call ask. One that did not means this
			// version no longer does what they say: nothing more is done.
			r.e.logf("claude: %s was done without asking", tool)
			r.fail(CodeConfig)
		}
		if !ok {
			continue
		}
		code := 0
		if c.IsError {
			code = executor.ExitUnknown
			var text string
			if json.Unmarshal(c.Content, &text) != nil {
				var parts []content
				if json.Unmarshal(c.Content, &parts) == nil && len(parts) > 0 {
					text = parts[0].Text
				}
			}
			if m := exitCode.FindStringSubmatch(text); m != nil {
				code, _ = strconv.Atoi(m[1])
			}
		}
		if t := executor.RecognizeTest(cmd, code); t != nil {
			r.mu.Lock()
			r.test = t
			r.mu.Unlock()
		}
	}
}

func (r *run) allow(id string, input json.RawMessage) {
	if len(input) == 0 {
		input = json.RawMessage("{}")
	}
	r.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id,
		"response": map[string]any{"behavior": "allow", "updatedInput": input}}})
}

func (r *run) deny(id, msg string, interrupt bool) {
	resp := map[string]any{"behavior": "deny", "message": msg}
	if interrupt {
		resp["interrupt"] = true
	}
	r.send(map[string]any{"type": "control_response", "response": map[string]any{
		"subtype": "success", "request_id": id, "response": resp}})
}

// judgeLoop judges the queued requests one at a time, in arrival order;
// none before init passed the check.
func (r *run) judgeLoop() {
	defer r.judging.Done()
	select {
	case <-r.initOK:
	case <-r.judgeCtx.Done():
	}
	for {
		p := r.q.next()
		if p == nil {
			return
		}
		j := executor.Judgement{Verdict: executor.Cancel}
		if r.judgeCtx.Err() == nil {
			j = r.cb.OnJudge(r.judgeCtx, p.req)
		}
		switch j.Verdict {
		case executor.Accept:
			r.allow(p.id, p.input)
		case executor.Cancel:
			r.deny(p.id, denyMessage, true)
		default:
			msg := j.Message
			if msg == "" {
				msg = denyMessage
			}
			r.deny(p.id, msg, false)
		}
	}
}

// end finishes the run. cause is "" when the result arrived, "cancel" when
// ctx ended, otherwise the error code that ended it.
func (r *run) end(ctx context.Context, cause string) executor.Result {
	// Waiting and queued requests are answered first (deny), so the
	// interrupt does not race their replies.
	r.stopJudg()
	r.q.close()
	r.judging.Wait()
	if cause != "" && cause != CodeExited {
		r.interrupt()
	}
	exit := r.closeProcess()

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.unasked {
		cause = CodeConfig // even when the turn's result came first
	}
	res := executor.Result{SessionID: r.sessionID, Reply: r.res.Result, Test: r.test}
	if res.Reply == "" {
		res.Reply = r.lastText
	}
	errText := strings.ToLower(r.res.Result + "\n" + r.stderr.String())
	switch {
	case !exit.Clean():
		res.Outcome = executor.Interrupted
	case ctx.Err() != nil:
		res.Outcome = executor.Cancelled
	case cause == "":
		if r.res.Subtype == "success" && !r.res.IsError {
			res.Outcome = executor.Succeeded
			break
		}
		res.Outcome, res.ErrorCode = executor.Failed, CodeTurnFailed
		switch {
		case unauthorized(errText):
			res.NeedsOwner, res.ErrorCode = executor.LoginExpired, CodeUnauthorized
		case r.limited || strings.Contains(errText, "usage limit") || strings.Contains(errText, "limit reached"):
			res.ErrorCode = CodeUsageLimit
		case networkBlocked(errText):
			res.ErrorCode = CodeNetwork
		case strings.Contains(errText, "issue with the selected model"):
			res.ErrorCode = CodeModel
		}
	case cause == CodeConfig:
		res.Outcome, res.NeedsOwner, res.ErrorCode = executor.Failed, executor.ConfigCheckFailed, CodeConfig
	case cause == CodeExited && r.req.SessionID != "" && strings.Contains(errText, "no conversation found"):
		res.Outcome, res.ErrorCode = executor.Failed, CodeResume
		res.SessionID = ""
	case cause == CodeExited && unauthorized(errText):
		res.Outcome, res.NeedsOwner, res.ErrorCode = executor.Failed, executor.LoginExpired, CodeUnauthorized
	default:
		res.Outcome, res.ErrorCode = executor.Failed, cause
	}
	if res.ErrorCode != "" {
		// The result text of a failed turn is the API's error, not the
		// owner's content; cut short all the same.
		r.e.logf("claude: run ended with %s; result: %.300q; stderr: %.300q", res.ErrorCode, r.res.Result, r.stderr.String())
	}
	return res
}

func unauthorized(text string) bool {
	for _, s := range []string{"please run /login", "invalid api key", "oauth token has expired", "authentication_error", "not logged in"} {
		if strings.Contains(text, s) {
			return true
		}
	}
	return false
}

// interrupt asks Claude Code to stop the turn and waits for the result.
func (r *run) interrupt() {
	select {
	case <-r.result:
		return
	case <-r.read:
		return
	default:
	}
	r.send(map[string]any{"type": "control_request", "request_id": "agentrelay-interrupt", "request": map[string]any{"subtype": "interrupt"}})
	select {
	case <-r.result:
	case <-r.read:
	case <-time.After(interruptTimeout):
	}
}

// closeProcess closes stdin, gives Claude Code exitWait to exit on its own
// (it writes the session on the way out), then stops the process group and
// reaps every recorded descendant.
func (r *run) closeProcess() proc.Exit {
	if r.g == nil {
		return proc.Exit{}
	}
	g := r.g
	r.g = nil
	r.wmu.Lock()
	r.stdin.Close()
	r.stdin = nil
	r.wmu.Unlock()
	select {
	case <-g.Exited():
	case <-time.After(exitWait):
	}
	exit := g.Stop(proc.Grace)
	select {
	case <-r.read:
	case <-time.After(exitWait):
	}
	return exit
}

// pending is a can_use_tool request not answered yet.
type pending struct {
	id    string
	input json.RawMessage
	req   executor.ActionRequest
}

// queue is the run's waiting queue: while one request waits for the owner
// every later one stays unanswered and is judged after it.
type queue struct {
	mu     sync.Mutex
	items  []*pending
	wake   chan struct{}
	closed bool
}

func newQueue() *queue { return &queue{wake: make(chan struct{}, 1)} }

func (q *queue) push(p *pending) bool {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, p)
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

// next returns the next request, or nil once closed and empty. After
// close the rest still come out, to be answered with Cancel.
func (q *queue) next() *pending {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			p := q.items[0]
			q.items = q.items[1:]
			q.mu.Unlock()
			return p
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil
		}
		<-q.wake
	}
}

func (q *queue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// tail keeps the last max bytes written to it.
type tail struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tail) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if len(t.b) > t.max {
		t.b = append([]byte(nil), t.b[len(t.b)-t.max:]...)
	}
	return len(p), nil
}

func (t *tail) String() string {
	if t == nil {
		return ""
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(bytes.TrimSpace(t.b))
}

// networkBlocked reports an API error that comes from the network rather
// than the account: the request was blocked before reaching the API (an
// unsupported region, without a proxy) or the connection failed.
func networkBlocked(errText string) bool {
	for _, k := range []string{"request blocked", "unsupported region", "http 403", "403 forbidden",
		"connection error", "unable to connect", "econnrefused", "etimedout", "enotfound"} {
		if strings.Contains(errText, k) {
			return true
		}
	}
	return false
}
