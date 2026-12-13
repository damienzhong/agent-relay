package dingtalksetup

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/setup"
)

// boundFx is a fixture with the owner bound (a draft line).
func boundFx(t *testing.T) (*fx, int64) {
	t.Helper()
	f := newFx(t)
	f.configure()
	f.push(ownerMsg("msgB", f.codeText()))
	f.until(stepCode, func(r setup.Result) bool { return r.Passed() })
	return f, f.bind()
}

// TestVerificationThreeLinks: the verification message goes the formal way
// (dedup key, im.Check against the draft binding): someone else's message
// with the token does not count; the owner's makes the real card renderer
// send the verification card and update it in place, with the same
// cardBizId; the three items pass in order and there is no button item.
func TestVerificationThreeLinks(t *testing.T) {
	f, id := boundFx(t)
	if r, _ := f.p.VerifyStatus(f.ctx, id); item(r, "message").Code != CodeNoTrial {
		t.Fatalf("before StartVerify: %s", show(r))
	}
	c, err := f.p.StartVerify(f.ctx, id)
	if err != nil || len(c.Text) != 4 || strings.Contains(c.Text, verifyWord) {
		t.Fatalf("challenge %+v %v", c, err)
	}
	r, _ := f.p.VerifyStatus(f.ctx, id)
	if len(r.Items) != 3 || !r.Waiting() || item(r, "message").Status != setup.Waiting {
		t.Fatalf("waiting: %s", show(r))
	}
	other := ownerMsg("msgV0", c.Text)
	other.SenderStaffID = "staff-someone-else"
	f.push(other)
	group := ownerMsg("msgV1", c.Text)
	group.ConversationType = "2"
	f.push(group)
	time.Sleep(50 * time.Millisecond)
	if r, _ := f.p.VerifyStatus(f.ctx, id); item(r, "message").Status != setup.Waiting {
		t.Fatalf("someone else's message counted: %s", show(r))
	}
	f.push(ownerMsg("msgV2", c.Text))
	f.push(ownerMsg("msgV2", c.Text)) // redelivered: one card
	deadline := time.Now().Add(30 * time.Second)
	for {
		r, _ = f.p.VerifyStatus(f.ctx, id)
		if r.Passed() || r.Failure() != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if !r.Passed() {
		t.Fatalf("verification: %s", show(r))
	}
	cards, ups := f.srv.Cards(), f.srv.Updates()
	if len(cards) != 1 || len(ups) != 1 || ups[0].BizID != cards[0].BizID || cards[0].Receiver != `{"userId":"`+staffA+`"}` {
		t.Fatalf("cards %+v updates %+v", cards, ups)
	}
	if !strings.Contains(cards[0].CardData, "正在检查这张卡片能不能原地更新") || !strings.Contains(ups[0].CardData, "卡片能更新") ||
		strings.Contains(ups[0].CardData, "收到了") {
		t.Fatalf("card data %s / %s", cards[0].CardData, ups[0].CardData)
	}
	if len(f.admitted()) != 0 {
		t.Fatalf("the verification message reached the scheduler: %+v", f.admitted())
	}
}

// TestVerificationCardRefused: a card the platform refuses (no send
// permission) fails 卡片已发出 and points back at 开通权限.
func TestVerificationCardRefused(t *testing.T) {
	f, id := boundFx(t)
	f.srv.Fail("/v1.0/im/v1.0/robot/interactiveCards/send",
		dingtalktest.Failure{Status: 403, Code: dingtalk.CodeNoPermission, Message: "没有调用该接口的权限"})
	c, err := f.p.StartVerify(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	f.push(ownerMsg("msgV9", c.Text))
	deadline := time.Now().Add(30 * time.Second)
	var r setup.Result
	for {
		r, _ = f.p.VerifyStatus(f.ctx, id)
		if r.Failure() != nil || time.Now().After(deadline) {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	it := item(r, "card_sent")
	if item(r, "message").Status != setup.Pass || it.Code != CodeCardSend || it.Fix == nil || it.Fix.Jump != "dingtalk/dt-permset" {
		t.Fatalf("refused card: %s %+v", show(r), it.Fix)
	}
}
