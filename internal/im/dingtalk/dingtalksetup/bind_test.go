package dingtalksetup

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/setup"
)

// TestCodeBindsTheOwner: the code arrives over the Stream connection and
// is taken by the hook (it never reaches the scheduler); the candidate
// shows the time, the chat type and the staffId's last 6 characters, with
// the app, corp, staffId, conversation and robot under 详细信息; the
// binding record has the platform's fields; Bound sends the welcome text
// to the owner; the same code again makes no new candidate.
func TestCodeBindsTheOwner(t *testing.T) {
	f := newFx(t)
	f.configure()
	if r := f.check(stepCode); !r.Waiting() {
		t.Fatalf("before the message: %s", show(r))
	}
	code := f.codeText()
	f.push(ownerMsg("msgCode1", " "+strings.ToLower(code)+"。"))
	r := f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	for _, it := range r.Items {
		if it.Status != setup.Pass {
			t.Fatalf("binding items: %s", show(r))
		}
	}
	if len(f.admitted()) != 0 {
		t.Fatalf("the code reached the scheduler: %+v", f.admitted())
	}
	c, _ := f.p.Candidate(f.ctx)
	if c == nil || !strings.Contains(c.Summary, "09:00:00") || !strings.Contains(c.Summary, "单聊") ||
		!strings.Contains(c.Summary, staffA[len(staffA)-6:]) || strings.Contains(c.Summary, staffA) {
		t.Fatalf("candidate %+v", c)
	}
	for _, s := range []string{clientA, corpA, staffA, convA, botA} {
		if !strings.Contains(c.Details, s) {
			t.Errorf("details lack %q: %s", s, c.Details)
		}
	}
	want := setup.BindingRecord{Platform: "dingtalk", AppID: dingtalk.AppID(clientA, botA), KeychainRef: dingtalk.SecretRef(clientA),
		TenantID: corpA, OwnerUserID: staffA, OwnerChatID: convA}
	if c.Binding != want {
		t.Fatalf("binding %+v\nwant %+v", c.Binding, want)
	}
	f.exec(`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (1, 'kiro', 'my-service', '', 'plain', 'plain', '', 0)`)
	f.exec(`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at) VALUES (1, 0, '/synthetic/ws', 'git', 'main', 0)`)
	f.bind()
	f.waitFor("the welcome text", func() bool { return len(f.srv.Messages()) == 1 })
	m := f.srv.Messages()[0]
	if m.MsgKey != "sampleText" || len(m.UserIDs) != 1 || m.UserIDs[0] != staffA || !strings.Contains(m.MsgParam, "绑定好了") ||
		!strings.Contains(m.MsgParam, "my-service") || !strings.Contains(m.MsgParam, "当前的分支") {
		t.Fatalf("welcome %+v", m)
	}
	if c, _ := f.p.Candidate(f.ctx); c != nil {
		t.Fatal("a candidate after Bound")
	}
	f.push(ownerMsg("msgCode2", code))
	if r := f.until(stepCode, func(r setup.Result) bool { return r.Failure() != nil }); item(r, "code").Code != CodeUsed {
		t.Fatalf("replay: %s", show(r))
	}
	if c, _ := f.p.Candidate(f.ctx); c != nil {
		t.Fatal("the replayed code made a candidate")
	}
}

// TestCodeRefusals: a group, an unpublished app (no senderStaffId, the fix
// points at 发布), another robot code, an expired code, a code voided by
// 「不是我」 and another employee's message after the owner's each make no
// candidate (or keep the first) and say why; a code that expired with no
// message at all points at 发布.
func TestCodeRefusals(t *testing.T) {
	f := newFx(t)
	f.configure()
	refuse := func(name string, mut func(*dingtalktest.Message), itemID, code string) setup.Result {
		t.Helper()
		m := ownerMsg("msg-"+name, f.codeText())
		mut(&m)
		f.push(m)
		r := f.until(stepCode, func(r setup.Result) bool { return r.Failure() != nil })
		if it := item(r, itemID); it.Status != setup.Fail || it.Code != code || it.Fix == nil {
			t.Fatalf("%s: %s", name, show(r))
		}
		if c, _ := f.p.Candidate(f.ctx); c != nil {
			t.Fatalf("%s made a candidate", name)
		}
		return r
	}
	refuse("group", func(m *dingtalktest.Message) { m.ConversationType, m.Title = "2", "合成群" }, "chat", CodeNotDirect)
	r := refuse("unpublished", func(m *dingtalktest.Message) { m.SenderStaffID = "" }, "staff", CodeNoStaff)
	if item(r, "staff").Fix.Jump != "dingtalk/dt-pub" {
		t.Fatalf("no staffId fix %+v", item(r, "staff").Fix)
	}
	refuse("other robot", func(m *dingtalktest.Message) { m.RobotCode = "dingotherrobot" }, "message", CodeOtherApp)
	refuse("no corp", func(m *dingtalktest.Message) { m.SenderCorpID = "" }, "message", CodeMalformed)
	old := f.codeText()
	f.clock.Advance(codeLife + time.Second)
	if f.codeText() == old {
		t.Fatal("the code did not change after 10 minutes")
	}
	f.push(ownerMsg("msg-expired", old))
	if r := f.until(stepCode, func(r setup.Result) bool { return item(r, "code").Status == setup.Fail }); item(r, "code").Code != CodeExpired {
		t.Fatalf("expired: %s", show(r))
	}
	// 「不是我」 voids the code; the page says so.
	f.push(ownerMsg("msg-cand", f.codeText()))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	voided := f.codeText()
	if err := f.p.Reject(f.ctx); err != nil {
		t.Fatal(err)
	}
	d, _ := f.step(stepCode).Data.(map[string]any)
	if f.codeText() == voided || !strings.Contains(d["hint"].(string), "作废") {
		t.Fatalf("after 不是我: %v", d)
	}
	f.push(ownerMsg("msg-voided", voided))
	if r := f.until(stepCode, func(r setup.Result) bool { return r.Failure() != nil }); item(r, "code").Code != CodeUsed {
		t.Fatalf("voided code: %s", show(r))
	}
	// The owner first, then someone else with the same code: the
	// candidate stays the owner.
	code := f.codeText()
	f.push(ownerMsg("msg-owner", code))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	other := ownerMsg("msg-other", code)
	other.SenderStaffID, other.ConversationID = "staff-someone-else", "cidOther=="
	f.push(other)
	time.Sleep(50 * time.Millisecond)
	if c, _ := f.p.Candidate(f.ctx); c == nil || c.Binding.OwnerUserID != staffA {
		t.Fatalf("candidate after the other employee: %+v", c)
	}
	// A code that runs out with no message: 搜不到机器人.
	if err := f.p.Reject(f.ctx); err != nil {
		t.Fatal(err)
	}
	f.p.mu.Lock()
	f.p.tried = nil
	f.p.mu.Unlock()
	f.codeText()
	f.clock.Advance(codeLife + time.Second)
	r = f.check(stepCode)
	if it := item(r, "message"); it.Code != CodeNoMessage || it.Fix == nil || it.Fix.Jump != "dingtalk/dt-pub" {
		t.Fatalf("no message in 10 minutes: %s", show(r))
	}
	if len(f.admitted()) != 0 {
		t.Fatalf("code messages reached the scheduler: %+v", f.admitted())
	}
}
