package codexapp

import (
	"bufio"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

func alive(pid int) bool { return pid > 0 && syscall.Kill(pid, 0) == nil }

// Cancelling a running turn: turn/interrupt (recorded: it returns at once
// and the command keeps running), turn/completed, stdin closed, and the
// command process, in its own process group, reaped.
func TestInterruptReapsProcesses(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "turn-interrupt", h.vars)
	h.start("")
	p := h.f.next()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(fx.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(fx.result(t, "turn/start", 0)))
	for _, l := range fx.server("item/started", "item/commandExecution/requestApproval") {
		p.send(l.raw)
	}
	p.expectReply("0") // sleep 120 accepted
	marker := fmt.Sprintf("agentrelay-codexapp-%d-%s", os.Getpid(), t.Name())
	p.control("spawn " + marker)
	child := <-p.spawned
	if !alive(child) {
		t.Fatal("no child")
	}
	time.Sleep(time.Second) // let the tracker record it
	h.cancel()
	in := p.expect("turn/interrupt")
	p.reply(in, "{}")
	for _, l := range fx.server("thread/status/changed", "turn/completed") {
		p.send(l.raw)
	}
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Cancelled {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	if alive(child) {
		syscall.Kill(child, syscall.SIGKILL)
		t.Fatal("the detached child is still running")
	}
}

// app-server that ignores the closed stdin is stopped with SIGTERM after
// exitWait; the result comes only after it is gone.
func TestStopWhenStdinIgnored(t *testing.T) {
	old := exitWait
	exitWait = 500 * time.Millisecond
	t.Cleanup(func() { exitWait = old })
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.control("ignore-eof")
	h.cancel()
	p.reply(p.expect("turn/interrupt"), "{}")
	p.send(loadFixture(t, "turn-interrupt", h.vars).server("turn/completed")[0].raw)
	p.waitEOF()
	r := h.wait()
	if r.res.Outcome != executor.Cancelled {
		t.Fatalf("result %+v", r.res)
	}
	if alive(p.hello.Pid) {
		t.Fatal("app-server still running")
	}
}

// Lines that are not JSON-RPC messages are skipped; an overlong
// notification is skipped; the turn goes on.
func TestMalformedAndOverlongNotification(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send("not json")
	p.send(`{"foo":1}`)
	p.send(`[1,2,3]`)
	p.control(`overlong {"method":"item/completed","params":{"threadId":"x","pad":`)
	r := finish(t, h, p)
	if r.res.Reply == "" {
		t.Error("reply lost")
	}
}

// An overlong request cannot be answered, so the run ends: the turn is
// interrupted and the result is a protocol error.
func TestOverlongRequestEndsRun(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.control(`overlong {"method":"item/commandExecution/requestApproval","id":77,"params":{"pad":`)
	p.reply(p.expect("turn/interrupt"), "{}")
	p.send(loadFixture(t, "turn-interrupt", h.vars).server("turn/completed")[0].raw)
	p.waitEOF()
	r := h.wait()
	if r.res.Outcome != executor.Failed || r.res.ErrorCode != CodeProtocol {
		t.Fatalf("result %+v", r.res)
	}
}

func bufioReader(s string) *bufio.Reader { return bufio.NewReaderSize(strings.NewReader(s), 16) }

func TestReadLine(t *testing.T) {
	long := strings.Repeat("y", 100)
	in := "a\n" + long + "\n" + `{"method":"m","params":{}}` + "\nlast"
	br := bufioReader(in)
	var got []string
	for {
		line, prefix, err := readLine(br, 50)
		if err != nil {
			break
		}
		if line == nil {
			if len(prefix) < 50 || !strings.HasPrefix(long, string(prefix)) {
				t.Errorf("prefix %q", prefix)
			}
			got = append(got, "long")
			continue
		}
		got = append(got, string(line))
	}
	if strings.Join(got, "|") != `a|long|{"method":"m","params":{}}|last` {
		t.Fatalf("lines %q", got)
	}
	for prefix, want := range map[string]bool{
		`{"method":"item/completed","params":{"x`:    true,
		`{"emittedAtMs":1,"method":"a","params":{`:   true,
		`{"method":"item/x/requestApproval","id":1,`: false,
		`{"id":3,"result":{"x`:                       false,
		`{"params":{"x`:                              false,
		`not json`:                                   false,
	} {
		if notificationPrefix([]byte(prefix)) != want {
			t.Errorf("notificationPrefix(%s) != %v", prefix, want)
		}
	}
}

// A turn that fails with HTTP 401 (recorded with an empty CODEX_HOME)
// needs the owner: login_expired.
func TestUnauthorizedTurn(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "turn-unauth", h.vars)
	h.start("")
	p := h.f.next()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(fx.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(fx.result(t, "turn/start", 0)))
	h.replay(p, fx)
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Failed || r.res.NeedsOwner != executor.LoginExpired || r.res.ErrorCode != CodeUnauthorized {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

func TestTurnOutcomes(t *testing.T) {
	for status, want := range map[string]string{
		`"interrupted","error":null`: CodeTurnInterrupted,
		`"failed","error":{"message":"x","codexErrorInfo":"usageLimitExceeded"}`:                                  CodeUsageLimit,
		`"failed","error":{"message":"x","codexErrorInfo":{"responseStreamDisconnected":{"httpStatusCode":500}}}`: CodeTurnFailed,
		`"failed","error":{"message":"x","codexErrorInfo":"unauthorized"}`:                                        CodeUnauthorized,
		`"failed","error":{"message":"x","codexErrorInfo":"modelNotFound"}`:                                       CodeModel,
	} {
		h := newHarness(t, executor.WorkspaceGit)
		h.start("")
		p := h.f.next()
		h.begin(p)
		p.sendf(`{"method":"turn/completed","params":{"threadId":"00000000-0000-0000-0000-000000000001","turn":{"id":"00000000-0000-0000-0000-000000000002","items":[],"status":%s}}}`, status)
		p.waitEOF()
		if r := h.wait(); r.res.Outcome != executor.Failed || r.res.ErrorCode != want {
			t.Errorf("%s: result %+v", status, r.res)
		}
	}
}

// app-server ending in the middle of the turn fails the run.
func TestExitMidTurn(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.control("exit 0")
	r := h.wait()
	if r.res.Outcome != executor.Failed || r.res.ErrorCode != CodeExited {
		t.Fatalf("result %+v", r.res)
	}
}

// Server requests other than the three approvals are answered at once,
// even while an approval waits for the owner, so none of them holds the
// turn: a JSON-RPC error, or cancel for MCP elicitations.
func TestUnknownServerRequests(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send(approvalLine(t, h.basic, methodCommandApproval, 2).raw)
	pending := j.next(t)
	// Shapes from generate-ts ServerRequest; none is sent by 0.174.0 in
	// these runs, so they are not recorded.
	th := `"threadId":"00000000-0000-0000-0000-000000000001","turnId":"00000000-0000-0000-0000-000000000002"`
	reqs := map[int]string{
		60: `{"method":"item/tool/requestUserInput","id":60,"params":{` + th + `,"itemId":"q","questions":[],"isBlocking":true,"autoResolutionMs":null}}`,
		61: `{"method":"mcpServer/elicitation/request","id":61,"params":{` + th + `,"serverName":"s","environmentId":null,"mode":"url","_meta":null,"message":"m","url":"https://example.invalid","elicitationId":"e"}}`,
		62: `{"method":"item/tool/call","id":62,"params":{` + th + `,"callId":"c","namespace":null,"tool":"t","arguments":{}}}`,
		63: `{"method":"account/chatgptAuthTokens/refresh","id":63,"params":{"reason":"unauthorized","previousAccountId":null}}`,
		64: `{"method":"attestation/generate","id":64,"params":{}}`,
		65: `{"method":"applyPatchApproval","id":65,"params":{"conversationId":"x","callId":"c","fileChanges":{},"reason":null,"grantRoot":null}}`,
		66: `{"method":"execCommandApproval","id":66,"params":{"conversationId":"x","callId":"c","approvalId":null,"command":["ls"],"cwd":"/","reason":null,"parsedCmd":[]}}`,
		67: `{"method":"something/new","id":67,"params":{}}`,
	}
	for id := 60; id <= 67; id++ {
		p.send(reqs[id])
		m := p.expectReply(fmt.Sprint(id))
		switch {
		case id == 61:
			if !sameJSON(m.Result, json.RawMessage(`{"action":"cancel","content":null,"_meta":null}`)) {
				t.Errorf("elicitation reply %s", m.Result)
			}
		case m.Error == nil || m.Error.Code != -32601:
			t.Errorf("request %d reply %+v %s", id, m.Error, m.Result)
		}
	}
	j.none(t, 200*time.Millisecond)
	pending.reply <- executor.Judgement{Verdict: executor.Accept}
	p.expectReply("3")
	finish(t, h, p)
}

// An action item that completes without an approval request is reported
// for the executor_auto audit record.
func TestUnjudgedItem(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	var done string
	for _, l := range h.basic.server("item/completed") {
		if strings.Contains(l.raw, `"type":"commandExecution"`) {
			done = l.raw
			break
		}
	}
	p.send(done) // no approval request came for it
	p.send(`{"method":"item/completed","params":{"threadId":"00000000-0000-0000-0000-000000000001","turnId":"t","item":{"type":"imageView","id":"iv1","path":"/etc/hosts"}}}`)
	p.send(`{"method":"item/completed","params":{"threadId":"00000000-0000-0000-0000-000000000001","turnId":"t","item":{"type":"reasoning","id":"r1","summary":[],"content":[]}}}`)
	finish(t, h, p)
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.unjudged) != 2 {
		t.Fatalf("unjudged %+v", h.unjudged)
	}
	if a := h.unjudged[0].Action; a.Kind != policy.KindCommand || a.Command != "/bin/zsh -c 'cat add.go'" || a.Cwd != h.env.workspace {
		t.Errorf("unjudged command %+v", a)
	}
	if a := h.unjudged[1].Action; a.Kind != policy.KindRead || strings.Join(a.Paths, ",") != "/etc/hosts" {
		t.Errorf("unjudged image view %+v", a)
	}
}

// The real runs, replayed end to end: MCP restart, approvals, the owner's
// approval, the round grant, the proxied push with turn/steer.
func TestReplayRealRuns(t *testing.T) {
	for _, kind := range []executor.WorkspaceKind{executor.WorkspaceGit, executor.WorkspacePlain} {
		t.Run(string(kind), func(t *testing.T) {
			h := newHarness(t, kind)
			fx := loadFixture(t, "real-"+string(kind), h.vars)
			var verdicts []executor.Judgement
			for _, l := range fx.lines {
				if l.client && l.msg.isResponse() {
					v := executor.Judgement{Verdict: executor.Verdict(decision(t, l.msg))}
					verdicts = append(verdicts, v)
				}
				if l.client && l.msg.Method == "turn/steer" {
					var sp struct {
						Input []struct{ Text string } `json:"input"`
					}
					json.Unmarshal(l.msg.Params, &sp)
					verdicts = append(verdicts, executor.Judgement{Verdict: executor.Decline, Message: sp.Input[0].Text})
				}
			}
			// a steer precedes its decline: move each message onto that decline
			var judged []executor.Judgement
			for i := 0; i < len(verdicts); i++ {
				if verdicts[i].Message != "" && i+1 < len(verdicts) {
					judged = append(judged, verdicts[i])
					i++
					continue
				}
				judged = append(judged, verdicts[i])
			}
			judge, seen := autoJudge(judged...)
			h.judge = judge
			h.start("")
			p := h.replayAll(fx)
			p.waitEOF()
			r := h.wait()
			if r.err != nil || r.res.Outcome != executor.Succeeded || r.res.Test == nil || r.res.Test.ExitCode != 0 {
				t.Fatalf("result %+v %v", r.res, r.err)
			}
			if len(seen()) != len(judged) || len(h.started) != 1 {
				t.Errorf("judged %d, want %d; started %v", len(seen()), len(judged), h.started)
			}
		})
	}
}
