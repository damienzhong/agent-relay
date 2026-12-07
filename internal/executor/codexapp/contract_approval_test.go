package codexapp

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/policy"
)

// The recorded basic turn: cat (accept), apply_patch notes.txt (accept), go
// test (accept), git branch -D (turn/steer, then decline), final answer.
func TestReplayAcceptAndSteerDecline(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, seen := autoJudge(
		executor.Judgement{Verdict: executor.Accept},
		executor.Judgement{Verdict: executor.Accept},
		executor.Judgement{Verdict: executor.Accept},
		executor.Judgement{Verdict: executor.Decline, Message: "AgentRelay: the owner did not approve this step (PROBE-basic). Skip it."},
	)
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	h.replay(p, h.basic)
	p.waitEOF()
	r := h.wait()
	if r.err != nil {
		t.Fatal(r.err)
	}
	res := r.res
	if res.Outcome != executor.Succeeded || res.ErrorCode != "" || res.NeedsOwner != "" {
		t.Fatalf("result %+v", res)
	}
	if !strings.Contains(res.Reply, "ar-probe-old") || !strings.HasPrefix(res.Reply, "1. `cat add.go`") {
		t.Errorf("reply %q is not the final answer", res.Reply)
	}
	if res.SessionID != "00000000-0000-0000-0000-000000000001" {
		t.Errorf("session %q", res.SessionID)
	}
	if res.Test == nil || *res.Test != (executor.TestResult{Command: "go test", ExitCode: 0}) {
		t.Errorf("test %+v", res.Test)
	}
	if res.Credits != 0 || len(res.Undelivered) != 0 {
		t.Errorf("credits %v undelivered %q", res.Credits, res.Undelivered)
	}
	acts := seen()
	if len(acts) != 4 {
		t.Fatalf("%d actions judged", len(acts))
	}
	want := []struct {
		kind    policy.Kind
		command string
		paths   []string
	}{
		{policy.KindCommand, "/bin/zsh -c 'cat add.go'", []string{h.env.workspace + "/add.go"}},
		{policy.KindWrite, "", []string{h.env.workspace + "/notes.txt"}},
		{policy.KindCommand, "/bin/zsh -c 'go test ./...'", nil},
		{policy.KindCommand, "/bin/zsh -c 'git branch -D ar-probe-old'", nil},
	}
	for i, w := range want {
		a := acts[i].Action
		if a.Executor != "codex" || a.Kind != w.kind || a.Command != w.command || strings.Join(a.Paths, ",") != strings.Join(w.paths, ",") || a.Cwd != h.env.workspace {
			t.Errorf("action %d = %+v, want %+v", i, a, w)
		}
		if acts[i].RequestID != itoaJSON(i) || acts[i].ItemID == "" || len(acts[i].Fingerprint) != 64 {
			t.Errorf("action %d ids %q %q %q", i, acts[i].RequestID, acts[i].ItemID, acts[i].Fingerprint)
		}
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if got := strings.Join(h.steps, "|"); got != "在跑 cat|改了 1 个文件|在跑 go test|在跑 git branch" {
		t.Errorf("steps %q", got)
	}
	if h.outputs < 50 || len(h.started) != 1 || len(h.unjudged) != 0 {
		t.Errorf("outputs %d started %v unjudged %v", h.outputs, h.started, h.unjudged)
	}
}

// A request waiting for the owner gets no reply: Codex does not time out,
// so AgentRelay keeps it pending. Stopping the task answers cancel, then
// interrupts the turn.
func TestPendingApprovalThenCancel(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	req := approvalLine(t, h.basic, methodCommandApproval, 2) // git branch -D
	p.send(req.raw)
	c := j.next(t)
	if !strings.Contains(c.req.Action.Command, "branch -D") {
		t.Fatalf("judged %+v", c.req.Action)
	}
	p.quiet(1500 * time.Millisecond) // no reply while the owner decides
	h.cancel()
	if d := decision(t, p.expectReply("3")); d != "cancel" {
		t.Errorf("decision %q, want cancel", d)
	}
	in := p.expect("turn/interrupt")
	var ip struct{ ThreadID, TurnID string }
	json.Unmarshal(in.Params, &ip)
	if ip.ThreadID != "00000000-0000-0000-0000-000000000001" || ip.TurnID != "00000000-0000-0000-0000-000000000002" {
		t.Errorf("turn/interrupt %s", in.Params)
	}
	p.reply(in, "{}")
	for _, l := range loadFixture(t, "turn-interrupt", h.vars).server("turn/completed") {
		p.send(l.raw)
	}
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Cancelled {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

// Decline (not the owner's) is replied as decline; accept as accept.
func TestDeclineWithoutMessage(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send(approvalLine(t, h.basic, methodCommandApproval, 0).raw)
	j.next(t).reply <- executor.Judgement{Verdict: executor.Decline}
	if d := decision(t, p.expectReply("0")); d != "decline" {
		t.Errorf("decision %q", d)
	}
	p.send(approvalLine(t, h.basic, methodCommandApproval, 1).raw)
	j.next(t).reply <- executor.Judgement{Verdict: executor.Accept, Message: "ignored with accept"}
	if d := decision(t, p.expectReply("2")); d != "accept" {
		t.Errorf("decision %q", d)
	}
	finish(t, h, p)
}

// finish completes the recorded turn and checks the run succeeded.
func finish(t *testing.T, h *harness, p *fakeProc) runResult {
	t.Helper()
	for _, l := range h.basic.server("turn/completed") {
		p.send(l.raw)
	}
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Succeeded {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	return r
}

// Two requests in one turn, the second from a sub-agent thread: while the
// first waits for the owner the second is neither judged nor answered; it
// is judged once the first is decided.
func TestSecondApprovalWaits(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	first := approvalLine(t, h.basic, methodCommandApproval, 2)
	sub := approvalLine(t, loadFixture(t, "turn-subagent", h.vars), methodCommandApproval, 0)
	p.send(first.raw)
	p.send(withID(t, sub.raw, 40))
	c1 := j.next(t)
	j.none(t, time.Second)
	p.quiet(500 * time.Millisecond)
	c1.reply <- executor.Judgement{Verdict: executor.Accept}
	if d := decision(t, p.expectReply("3")); d != "accept" {
		t.Errorf("first %q", d)
	}
	c2 := j.next(t)
	if !strings.Contains(c2.req.Action.Command, "git status --short") {
		t.Errorf("second judged %+v", c2.req.Action)
	}
	c2.reply <- executor.Judgement{Verdict: executor.Accept}
	if d := decision(t, p.expectReply("40")); d != "accept" {
		t.Errorf("second %q", d)
	}
	finish(t, h, p)
}

// Stopping with requests in the waiting queue answers all of them cancel.
func TestCancelAnswersWaitingQueue(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send(approvalLine(t, h.basic, methodCommandApproval, 2).raw)
	p.send(withID(t, approvalLine(t, h.basic, methodCommandApproval, 1).raw, 41))
	j.next(t)
	time.Sleep(200 * time.Millisecond) // let the second request reach the queue
	h.cancel()
	got := map[string]string{}
	for i := 0; i < 2; i++ {
		m := p.recv()
		if !m.isResponse() {
			t.Fatalf("client sent %s, want replies", m.Method)
		}
		got[string(m.ID)] = decision(t, m)
	}
	if got["3"] != "cancel" || got["41"] != "cancel" {
		t.Errorf("replies %v", got)
	}
	j.none(t, 300*time.Millisecond)
	p.reply(p.expect("turn/interrupt"), "{}")
	p.send(loadFixture(t, "turn-interrupt", h.vars).server("turn/completed")[0].raw)
	p.waitEOF()
	if r := h.wait(); r.res.Outcome != executor.Cancelled {
		t.Fatalf("result %+v", r.res)
	}
}

// The recorded sub-agent turn: the sub-agent's command comes from another
// thread and is judged like any other; the reply is the main thread's.
func TestReplaySubAgent(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	sub := loadFixture(t, "turn-subagent", h.vars)
	judge, seen := autoJudge()
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(sub.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(sub.result(t, "turn/start", 0)))
	h.replay(p, sub)
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Succeeded || r.res.Reply != "`?? notes.txt`" {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	acts := seen()
	if len(acts) != 1 || acts[0].Action.Command != "/bin/zsh -c 'git status --short'" {
		t.Fatalf("judged %+v", acts)
	}
	var sp commandParams
	json.Unmarshal(sub.server(methodCommandApproval)[0].msg.Params, &sp)
	if sp.ThreadID == r.res.SessionID {
		t.Fatal("the recorded request is not from a sub-agent thread")
	}
}

// Judge's message with Decline goes into the request's turn with
// turn/steer before the decline: the push AgentRelay made for the AI.
func TestPushSteerThenDecline(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	push := approvalLine(t, h.basic, methodCommandApproval, 2).raw
	push = strings.ReplaceAll(push, "git branch -D ar-probe-old", "git push origin ar/1/probe")
	p.send(push)
	c := j.next(t)
	if c.req.Action.Command != "/bin/zsh -c 'git push origin ar/1/probe'" {
		t.Fatalf("judged %+v", c.req.Action)
	}
	msg := "AgentRelay 已代为执行：推送了 ar/1/probe 到 origin。不要自己再执行这一步，继续其余工作"
	c.reply <- executor.Judgement{Verdict: executor.Decline, Message: msg}
	steer := p.expect("turn/steer")
	var sp struct {
		ThreadID       string `json:"threadId"`
		ExpectedTurnID string `json:"expectedTurnId"`
		Input          []struct {
			Type, Text string
		} `json:"input"`
	}
	json.Unmarshal(steer.Params, &sp)
	if sp.ThreadID != "00000000-0000-0000-0000-000000000001" || sp.ExpectedTurnID != "00000000-0000-0000-0000-000000000002" ||
		len(sp.Input) != 1 || sp.Input[0].Type != "text" || sp.Input[0].Text != msg {
		t.Errorf("turn/steer %s", steer.Params)
	}
	p.quiet(300 * time.Millisecond) // the decline waits for the steer
	p.reply(steer, `{"turnId":"00000000-0000-0000-0000-000000000002"}`)
	if d := decision(t, p.expectReply("3")); d != "decline" {
		t.Errorf("decision %q", d)
	}
	r := finish(t, h, p)
	if len(r.res.Undelivered) != 0 {
		t.Errorf("undelivered %q", r.res.Undelivered)
	}
}

// The owner declined, or the approval expired: the scheduler's decline
// carries the words Kiro's continuation gets (kiro.DeclinedPrompt), and
// Codex hears them with turn/steer in the request's turn before the
// decline is sent (design「确认请求」).
func TestOwnerDeclineSteersBeforeDecline(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	j := newJudges()
	h.judge = j.judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send(approvalLine(t, h.basic, methodCommandApproval, 2).raw) // git branch -D
	c := j.next(t)
	msg := kiro.DeclinedPrompt("删除副本以外的数据或分支（git branch）")
	c.reply <- executor.Judgement{Verdict: executor.Decline, Message: msg}
	steer := p.expect("turn/steer")
	var sp struct {
		ThreadID       string `json:"threadId"`
		ExpectedTurnID string `json:"expectedTurnId"`
		Input          []struct {
			Type, Text string
		} `json:"input"`
	}
	json.Unmarshal(steer.Params, &sp)
	if sp.ThreadID != "00000000-0000-0000-0000-000000000001" || sp.ExpectedTurnID != "00000000-0000-0000-0000-000000000002" ||
		len(sp.Input) != 1 || sp.Input[0].Type != "text" || sp.Input[0].Text != msg ||
		!strings.HasPrefix(msg, "主人没有同意：") || !strings.HasSuffix(msg, "并在结果里说明哪一步没做。") {
		t.Errorf("turn/steer %s", steer.Params)
	}
	p.quiet(300 * time.Millisecond) // the decline waits for the steer
	p.reply(steer, `{"turnId":"00000000-0000-0000-0000-000000000002"}`)
	if d := decision(t, p.expectReply("3")); d != "decline" {
		t.Errorf("decision %q", d)
	}
	if r := finish(t, h, p); len(r.res.Undelivered) != 0 {
		t.Errorf("undelivered %q", r.res.Undelivered)
	}
}

// When turn/steer fails the message is returned in Result.Undelivered and
// the request is still declined.
func TestSteerFailureIsUndelivered(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, _ := autoJudge(executor.Judgement{Verdict: executor.Decline, Message: "result for the next round"})
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	p.send(approvalLine(t, h.basic, methodCommandApproval, 2).raw)
	p.replyError(p.expect("turn/steer"), -32600, "expected turn mismatch")
	if d := decision(t, p.expectReply("3")); d != "decline" {
		t.Errorf("decision %q", d)
	}
	r := finish(t, h, p)
	if strings.Join(r.res.Undelivered, "|") != "result for the next round" {
		t.Errorf("undelivered %q", r.res.Undelivered)
	}
}

// item/permissions/requestApproval never grants anything, even when the
// judge accepts.
func TestPermissionsNeverGranted(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, seen := autoJudge(executor.Judgement{Verdict: executor.Accept})
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	// Shape from generate-ts PermissionsRequestApprovalParams (not recorded:
	// request_permissions is off in 0.174.0).
	p.sendf(`{"method":"item/permissions/requestApproval","id":50,"params":{"threadId":"00000000-0000-0000-0000-000000000001","turnId":"00000000-0000-0000-0000-000000000002","itemId":"perm-1","environmentId":"local","startedAtMs":1,"cwd":%q,"reason":"need more","permissions":{"network":{"enabled":true},"fileSystem":{"read":["/etc"],"write":[%q]}}}}`,
		h.env.workspace, h.env.home)
	m := p.expectReply("50")
	if !sameJSON(m.Result, json.RawMessage(`{"permissions":{},"scope":"turn"}`)) {
		t.Errorf("reply %s", m.Result)
	}
	a := seen()[0].Action
	if a.Kind != policy.KindPermission || strings.Join(a.Paths, ",") != "/etc,"+h.env.home || !strings.Contains(a.Command, "fileSystem") {
		t.Errorf("action %+v", a)
	}
	finish(t, h, p)
}

// writeStdin cannot be graded from the command text: it is an stdin action
// (policy: ask.undecidable).
func TestWriteStdinIsUndecidable(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, seen := autoJudge()
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	req := approvalLine(t, h.basic, methodCommandApproval, 1).raw
	req = strings.Replace(req, `"kind":"command"`, `"kind":"writeStdin","approvalId":"stdin-1"`, 1)
	p.send(req)
	p.expectReply("2")
	if a := seen()[0].Action; a.Kind != policy.KindStdin || !strings.Contains(a.Command, "go test") {
		t.Errorf("action %+v", a)
	}
	finish(t, h, p)
}

// A file change that writes outside the writable range is never accepted:
// approved actions stay in the sandbox.
func TestAcceptedFileChangeOutsideIsDeclined(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, seen := autoJudge(executor.Judgement{Verdict: executor.Accept})
	h.judge = judge
	h.start("")
	p := h.f.next()
	h.begin(p)
	outside := h.env.root + "/outside/x.txt"
	started := h.basic.server("item/started")
	var fc string
	for _, l := range started {
		if strings.Contains(l.raw, `"type":"fileChange"`) {
			fc = l.raw
		}
	}
	p.send(strings.ReplaceAll(fc, h.env.workspace+"/notes.txt", outside))
	p.send(approvalLine(t, h.basic, methodFileChangeApproval, 0).raw)
	steer := p.expect("turn/steer")
	if !strings.Contains(string(steer.Params), "可写范围以外") {
		t.Errorf("steer %s", steer.Params)
	}
	p.reply(steer, `{"turnId":"00000000-0000-0000-0000-000000000002"}`)
	if d := decision(t, p.expectReply("1")); d != "decline" {
		t.Errorf("decision %q", d)
	}
	if a := seen()[0].Action; a.Kind != policy.KindWrite || strings.Join(a.Paths, ",") != outside {
		t.Errorf("action %+v", a)
	}
	finish(t, h, p)
}
