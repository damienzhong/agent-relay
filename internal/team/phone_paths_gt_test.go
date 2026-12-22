package team

import (
	"strings"
	"testing"
)

// P2.3.3 global test: the phone's replies about a design (设计稿) name where
// to look in the console, never a folder of this Mac.
func TestGTDesignReplyHasNoPathOfThisMac(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	n.state(id, "pending")
	for _, opt := range []string{PhoneDesign} {
		_, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, DesignOption(opt, 1), "evt-gt-design-"+opt)
		if err != nil || !strings.Contains(text, "能看到设计稿大图") || strings.Contains(text, n.env.Handoff) || strings.Contains(text, "设计稿在：") {
			t.Fatalf("%s: %v %q", opt, err, text)
		}
	}
}
