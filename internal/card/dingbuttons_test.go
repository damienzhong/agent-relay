package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
)

// buttonOut is a DingTalk sender whose chat "cid-buttons" has a card
// template (im.ButtonCards).
type buttonOut struct{ im.Outbound }

func (buttonOut) CardButtons(chatID string) bool { return chatID == "cid-buttons" }

// TestDingTalkButtonsPerChat (task 22): a DingTalk chat whose line has a
// card template gets the Lark cards' buttons and no long-press hints; a
// chat without one keeps the hints and has no buttons.
func TestDingTalkButtonsPerChat(t *testing.T) {
	n := &Notifier{cfg: Config{Outbound: func(id im.ID) im.Outbound { return buttonOut{} }}, loc: time.UTC}
	v := &approvalView{ApprovalID: 3, Number: 15, Summary: "推送和 PR（git push）", RuleID: "git_push", State: "pending"}
	with := n.pen(DingTalk, "cid-buttons").approval(v)
	if len(with.Buttons) != 2 || with.Buttons[0].Callback.Option != im.OptionApprove || strings.Contains(with.Body, "长按") {
		t.Fatalf("with a template: %+v", with)
	}
	without := n.pen(DingTalk, "cid-plain").approval(v)
	if len(without.Buttons) != 0 || !strings.Contains(without.Body, "长按这张卡片回复「同意」或「不同意」") {
		t.Fatalf("without a template: %+v", without)
	}
	if lark := n.pen(Lark, "oc_x").approval(v); len(lark.Buttons) != 2 {
		t.Fatalf("Lark: %+v", lark)
	}
}
