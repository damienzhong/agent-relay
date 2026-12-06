package codexapp

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// judgeCall is one Judge call; the test answers it.
type judgeCall struct {
	req   executor.ActionRequest
	ctx   context.Context
	reply chan executor.Judgement
}

// judges records Judge calls and blocks each until the test answers it or
// its context ends (then it returns Cancel, as the scheduler does).
type judges struct{ calls chan judgeCall }

func newJudges() *judges { return &judges{calls: make(chan judgeCall, 32)} }

func (j *judges) judge(ctx context.Context, req executor.ActionRequest) executor.Judgement {
	c := judgeCall{req: req, ctx: ctx, reply: make(chan executor.Judgement, 1)}
	j.calls <- c
	select {
	case v := <-c.reply:
		return v
	case <-ctx.Done():
		return executor.Judgement{Verdict: executor.Cancel}
	}
}

func (j *judges) next(t *testing.T) judgeCall {
	t.Helper()
	select {
	case c := <-j.calls:
		return c
	case <-time.After(20 * time.Second):
		t.Fatal("Judge was not called")
		return judgeCall{}
	}
}

func (j *judges) none(t *testing.T, d time.Duration) {
	t.Helper()
	select {
	case c := <-j.calls:
		t.Fatalf("unexpected Judge call for %+v", c.req.Action)
	case <-time.After(d):
	}
}

// autoJudge answers in order; after the last one it accepts.
func autoJudge(verdicts ...executor.Judgement) (func(context.Context, executor.ActionRequest) executor.Judgement, func() []executor.ActionRequest) {
	var mu sync.Mutex
	var seen []executor.ActionRequest
	return func(_ context.Context, req executor.ActionRequest) executor.Judgement {
			mu.Lock()
			defer mu.Unlock()
			seen = append(seen, req)
			if len(seen) <= len(verdicts) {
				return verdicts[len(seen)-1]
			}
			return executor.Judgement{Verdict: executor.Accept}
		}, func() []executor.ActionRequest {
			mu.Lock()
			defer mu.Unlock()
			return append([]executor.ActionRequest(nil), seen...)
		}
}

type runResult struct {
	res executor.Result
	err error
}

// harness runs the executor against the fake app-server.
type harness struct {
	t    *testing.T
	env  *testEnv
	f    *fake
	e    *Executor
	vars map[string]string

	mu       sync.Mutex
	steps    []string
	outputs  int
	started  []int
	unjudged []executor.ActionRequest
	judge    func(context.Context, executor.ActionRequest) executor.Judgement
	startErr error
	dirErr   error // returned by CheckCodexDir
	dirCalls int

	cancel context.CancelFunc
	done   chan runResult

	basic  *fixture // turn-basic: initialize, account/read, thread/start, turn/start results
	config *fixture // config-restart: config/read with every override in place
}

func newHarness(t *testing.T, kind executor.WorkspaceKind) *harness {
	return newHarnessEnv(t, newTestEnv(t, kind))
}

func newHarnessEnv(t *testing.T, env *testEnv) *harness {
	t.Helper()
	h := &harness{t: t, env: env, f: newFake(t, "0.174.0"), vars: env.vars()}
	h.e = env.executor(h.f.bin)
	h.e.Logf = t.Logf
	h.e.Unjudged = func(_ executor.Request, a executor.ActionRequest) {
		h.mu.Lock()
		h.unjudged = append(h.unjudged, a)
		h.mu.Unlock()
	}
	h.e.CheckCodexDir = func(_ context.Context, req executor.Request) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		h.dirCalls++
		return h.dirErr
	}
	h.basic = loadFixture(t, "turn-basic", h.vars)
	if env.kind == executor.WorkspaceGit && env.task == 1 {
		h.config = loadFixture(t, "config-restart", h.vars)
	}
	return h
}

func (h *harness) callbacks() executor.Callbacks {
	return executor.Callbacks{
		Started: func(pid int, _ time.Time) error {
			h.mu.Lock()
			defer h.mu.Unlock()
			h.started = append(h.started, pid)
			return h.startErr
		},
		Step: func(s executor.Step) {
			h.mu.Lock()
			h.steps = append(h.steps, s.Text)
			h.mu.Unlock()
		},
		Output: func() {
			h.mu.Lock()
			h.outputs++
			h.mu.Unlock()
		},
		Judge: func(ctx context.Context, req executor.ActionRequest) executor.Judgement {
			if h.judge == nil {
				return executor.Judgement{Verdict: executor.Accept}
			}
			return h.judge(ctx, req)
		},
	}
}

// start runs the executor in the background.
func (h *harness) start(session string) {
	h.startReq(h.env.request(session))
}

func (h *harness) startReq(req executor.Request) {
	ctx, cancel := context.WithCancel(context.Background())
	h.cancel = cancel
	h.done = make(chan runResult, 1)
	cb := h.callbacks()
	go func() {
		res, err := h.e.Run(ctx, req, cb)
		h.done <- runResult{res, err}
	}()
	h.t.Cleanup(cancel)
}

func (h *harness) wait() runResult {
	h.t.Helper()
	select {
	case r := <-h.done:
		return r
	case <-time.After(90 * time.Second):
		h.t.Fatal("Run did not return")
		return runResult{}
	}
}

// configResult is config/read with every override in place.
func (h *harness) configResult() string {
	return string(h.config.result(h.t, "config/read", 1))
}

// opening plays initialize, config/read and account/read.
func (h *harness) opening(p *fakeProc, config string) {
	h.t.Helper()
	p.reply(p.expect("initialize"), string(h.basic.result(h.t, "initialize", 0)))
	p.expect("initialized")
	cr := p.expect("config/read")
	var params struct {
		Cwd           string `json:"cwd"`
		IncludeLayers bool   `json:"includeLayers"`
	}
	json.Unmarshal(cr.Params, &params)
	if params.Cwd != h.env.copy || !params.IncludeLayers {
		h.t.Errorf("config/read params %s", cr.Params)
	}
	p.reply(cr, config)
	p.reply(p.expect("account/read"), string(h.basic.result(h.t, "account/read", 0)))
}

// begin plays a whole start: opening, thread/start, turn/start.
func (h *harness) begin(p *fakeProc) {
	h.t.Helper()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(h.basic.result(h.t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(h.basic.result(h.t, "turn/start", 0)))
}

// replay plays the recorded turn after its turn/start.
func (h *harness) replay(p *fakeProc, fx *fixture) {
	h.t.Helper()
	for i, l := range fx.lines {
		if l.client && l.msg.Method == "turn/start" {
			h.replayLines(p, fx.lines[i+1:])
			return
		}
	}
	h.t.Fatal("no turn/start in the fixture")
}

// replayAll plays a whole recording, one fake process per recorded
// app-server process, and returns the last one.
func (h *harness) replayAll(fx *fixture) *fakeProc {
	h.t.Helper()
	var p *fakeProc
	last := fx.lines[len(fx.lines)-1].process
	for n := 1; n <= last; n++ {
		if p != nil {
			p.waitEOF()
		}
		p = h.f.next()
		var lines []fxLine
		for _, l := range fx.lines {
			if l.process == n {
				lines = append(lines, l)
			}
		}
		h.replayLines(p, lines)
	}
	return p
}

// replayLines plays recorded lines: app-server lines are sent in order;
// each recorded client line must be matched by the executor before the
// replay goes on. A matched client request gets the recorded response; a
// recorded reply to an approval request must equal the executor's.
func (h *harness) replayLines(p *fakeProc, lines []fxLine) {
	h.t.Helper()
	for i, l := range lines {
		switch {
		case !l.client && l.msg.isResponse():
			// sent when its request is matched
		case !l.client:
			p.send(l.raw)
		case l.msg.isRequest():
			m := p.expect(l.msg.Method)
			resp := responseIn(h.t, lines[i+1:], l.msg.ID)
			if resp.Error != nil {
				p.replyError(m, resp.Error.Code, resp.Error.Message)
			} else {
				p.reply(m, string(resp.Result))
			}
		case l.msg.isResponse():
			m := p.expectReply(string(l.msg.ID))
			if !sameJSON(m.Result, l.msg.Result) {
				h.t.Errorf("reply to request %s = %s, recorded %s", l.msg.ID, m.Result, l.msg.Result)
			}
		default:
			p.expect(l.msg.Method)
		}
	}
}

// responseIn finds the recorded app-server response to a client request.
func responseIn(t *testing.T, lines []fxLine, id json.RawMessage) message {
	t.Helper()
	for _, l := range lines {
		if !l.client && l.msg.isResponse() && string(l.msg.ID) == string(id) {
			return l.msg
		}
	}
	t.Fatalf("no recorded response to %s", id)
	return message{}
}

func sameJSON(a, b json.RawMessage) bool {
	var x, y any
	if json.Unmarshal(a, &x) != nil || json.Unmarshal(b, &y) != nil {
		return false
	}
	xa, _ := json.Marshal(x)
	ya, _ := json.Marshal(y)
	return string(xa) == string(ya)
}

func decision(t *testing.T, m message) string {
	t.Helper()
	var r struct {
		Decision string `json:"decision"`
	}
	if err := json.Unmarshal(m.Result, &r); err != nil {
		t.Fatalf("reply %s: %v", m.Result, err)
	}
	return r.Decision
}

// approvalLine returns the n-th recorded command approval request.
func approvalLine(t *testing.T, fx *fixture, method string, n int) fxLine {
	t.Helper()
	ls := fx.server(method)
	if len(ls) <= n {
		t.Fatalf("no recorded %s #%d", method, n)
	}
	return ls[n]
}

// withID rewrites the id of a recorded server request.
func withID(t *testing.T, raw string, id int) string {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	m["id"] = json.RawMessage(itoaJSON(id))
	b, _ := json.Marshal(m)
	return string(b)
}

func itoaJSON(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// edit applies f to the JSON value raw and returns the result.
func edit(t *testing.T, raw string, f func(map[string]any)) string {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		t.Fatal(err)
	}
	f(m)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func obj(m map[string]any, path ...string) map[string]any {
	for _, k := range path {
		m = m[k].(map[string]any)
	}
	return m
}
