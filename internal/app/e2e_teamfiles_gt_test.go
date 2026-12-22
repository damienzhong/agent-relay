package app_test

import (
	"context"
	"encoding/json"
	"os"
	"strings"
	"testing"

	"agentrelay/internal/im/devchat"
	"agentrelay/internal/team"
)

// P2.3.3 global test, over the stand-in Lark channel: a restart between
// the push and the owner's 重新发送原件 loses nothing and sends nothing
// twice; a replay of the product card after the restart sends no file
// again; no card or reply names a path of this Mac; no AI runs.
func TestE2EFilesRestart(t *testing.T) {
	b := newBackend(t, devchat.Lark, "kiro")
	id, _ := b.productNeed()
	ctx := context.Background()
	card, err := team.ProductCard(ctx, b.sys.DB, mustEnv(b, id), id)
	if err != nil {
		t.Fatal(err)
	}
	b.post("/api/fail", map[string]any{"channel": devchat.Lark, "files": 1}, nil)
	b.sys.PostProduct(ctx, card)
	var resend devchat.Message
	b.eventually("the 附件没有送达 card", func() bool { m, ok := b.cardWith("截图没有送达"); resend = m; return ok })
	if f := b.filesSent(); strings.Join(f, ",") != "02-invite.png image,03-flow.mp4 file" {
		t.Fatalf("first push %v", f)
	}
	b.restart()
	// The card of the same version posted again (a replay): no file again.
	card, err = team.ProductCard(ctx, b.sys.DB, mustEnv(b, id), id)
	if err != nil {
		t.Fatal(err)
	}
	b.sys.PostProduct(ctx, card)
	b.eventually("the replayed product card", func() bool {
		n := 0
		for _, m := range b.messages() {
			if m.Card != nil && strings.Contains(m.Card.Body, "截图与录屏") {
				n++
			}
		}
		return n == 2
	})
	if f := b.filesSent(); len(f) != 2 {
		t.Fatalf("a replay sent files again: %v", f)
	}
	// The old card still works after the restart, once.
	b.click(resend.ID, "重新发送原件")
	b.eventually("the resent screenshot", func() bool { return len(b.filesSent()) == 3 })
	b.click(resend.ID, "重新发送原件")
	b.eventually("the second answer", func() bool { _, ok := b.cardWith("已经发到手机了"); return ok })
	if f := b.filesSent(); len(f) != 3 || f[2] != "01-members.png image" {
		t.Fatalf("files %v", f)
	}
	// Nothing the phone got names this Mac's folders.
	raw, _ := json.Marshal(b.messages())
	for _, p := range []string{b.root, os.Getenv("HOME")} {
		if p != "" && p != "/" && strings.Contains(string(raw), p) {
			t.Fatalf("a path of this Mac reached the phone: %s", p)
		}
	}
	if n := b.n("SELECT COUNT(*) FROM team_run"); n != 0 {
		t.Fatalf("%d team runs", n)
	}
	if n := b.n("SELECT COUNT(*) FROM team_resend WHERE state='sent'"); n != 3 {
		t.Fatalf("%d sent rows", n)
	}
}
