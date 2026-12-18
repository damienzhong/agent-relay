package codexapp

import (
	"encoding/json"
	"strings"
	"testing"

	"agentrelay/internal/executor"
)

// fullThread is thread/start's response for sandbox danger-full-access, as
// codex-cli 0.178.0-alpha.5 answers it: sandbox dangerFullAccess and no
// active permission profile.
func fullThread(t *testing.T, method string, fx *fixture) string {
	return edit(t, string(fx.result(t, method, 0)), func(m map[string]any) {
		m["sandbox"] = map[string]any{"type": "dangerFullAccess"}
		m["activePermissionProfile"] = nil
	})
}

// beginFull starts a run with 完全权限 and plays it up to the turn; it
// returns thread/start's params.
func beginFull(t *testing.T, h *harness) (*fakeProc, map[string]any) {
	t.Helper()
	req := h.env.request("")
	req.FullAccess = true
	h.startReq(req)
	p := h.f.next()
	h.opening(p, h.configResult())
	ts := p.expect("thread/start")
	p.reply(ts, fullThread(t, "thread/start", h.basic))
	p.reply(p.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
	var tp map[string]any
	_ = json.Unmarshal(ts.Params, &tp)
	return p, tp
}

// 完全权限: the thread asks for danger-full-access, the approval policy
// stays untrusted (every action is still judged and audited), and the
// dangerFullAccess thread passes the sandbox check. The --config overrides
// are the same as without it.
func TestFullAccessThread(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	p, tp := beginFull(t, h)
	finish(t, h, p)
	want := map[string]any{"cwd": h.env.workspace, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "ephemeral": false, "serviceName": "agentrelay",
		"developerInstructions": executor.FileReturnInstructions, "sandbox": "danger-full-access"}
	if !sameJSON(mustJSON(tp), mustJSON(want)) {
		t.Errorf("thread/start params %s", mustJSON(tp))
	}
	if o := strings.Join(p.overrides(), " "); !strings.Contains(o, `default_permissions="agentrelay"`) {
		t.Errorf("overrides %s", o)
	}
}

// Without 完全权限 the thread carries no sandbox (TestThreadAndTurnParams);
// with it, a thread that still comes back sandboxed is refused, so the
// owner never runs a sandboxed 完全权限 task without knowing.
func TestFullAccessSandboxedThreadRefused(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	req := h.env.request("")
	req.FullAccess = true
	h.startReq(req)
	p := h.f.next()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
	p.reply(p.expect("thread/delete"), "{}")
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Failed || r.res.ErrorCode != CodeSandbox {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

// A resumed thread under 完全权限 asks for danger-full-access too.
func TestFullAccessResume(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "turn-resume", h.vars)
	req := h.env.request("00000000-0000-0000-0000-000000000001")
	req.FullAccess = true
	h.startReq(req)
	p := h.f.next()
	h.opening(p, h.configResult())
	rs := p.expect("thread/resume")
	var rp map[string]any
	_ = json.Unmarshal(rs.Params, &rp)
	if rp["sandbox"] != "danger-full-access" || rp["approvalPolicy"] != "untrusted" {
		t.Errorf("thread/resume params %s", rs.Params)
	}
	p.reply(rs, fullThread(t, "thread/resume", fx))
	p.reply(p.expect("turn/start"), string(fx.result(t, "turn/start", 0)))
	h.replay(p, fx)
	p.waitEOF()
	if r := h.wait(); r.err != nil || r.res.Outcome != executor.Succeeded {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

// Under 完全权限 an accepted file change outside the workspace goes
// through: there is no writable range.
func TestFullAccessFileChangeOutsideAccepted(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	judge, seen := autoJudge(executor.Judgement{Verdict: executor.Accept})
	h.judge = judge
	p, _ := beginFull(t, h)
	outside := h.env.root + "/outside/x.txt"
	var fc string
	for _, l := range h.basic.server("item/started") {
		if strings.Contains(l.raw, `"type":"fileChange"`) {
			fc = l.raw
		}
	}
	p.send(strings.ReplaceAll(fc, h.env.workspace+"/notes.txt", outside))
	p.send(approvalLine(t, h.basic, methodFileChangeApproval, 0).raw)
	if d := decision(t, p.expectReply("1")); d != "accept" {
		t.Errorf("decision %q", d)
	}
	if a := seen()[0].Action; strings.Join(a.Paths, ",") != outside {
		t.Errorf("action %+v", a)
	}
	finish(t, h, p)
}

// Under 完全权限 an accepted permissions request gets what it asked for;
// a declined one still gets nothing.
func TestFullAccessPermissionsGranted(t *testing.T) {
	for _, v := range []executor.Verdict{executor.Accept, executor.Decline} {
		h := newHarness(t, executor.WorkspaceGit)
		judge, _ := autoJudge(executor.Judgement{Verdict: v})
		h.judge = judge
		p, _ := beginFull(t, h)
		perms := `{"network":{"enabled":true},"fileSystem":{"read":["/etc"],"write":[` + mustQuote(h.env.home) + `]}}`
		p.sendf(`{"method":"item/permissions/requestApproval","id":50,"params":{"threadId":"00000000-0000-0000-0000-000000000001","turnId":"00000000-0000-0000-0000-000000000002","itemId":"perm-1","environmentId":"local","startedAtMs":1,"cwd":%q,"reason":"need more","permissions":%s}}`,
			h.env.workspace, perms)
		want := `{"permissions":` + perms + `,"scope":"turn"}`
		if v == executor.Decline {
			want = `{"permissions":{},"scope":"turn"}`
		}
		if m := p.expectReply("50"); !sameJSON(m.Result, json.RawMessage(want)) {
			t.Errorf("%s: reply %s", v, m.Result)
		}
		finish(t, h, p)
	}
}

func mustQuote(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}
