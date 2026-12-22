package app

import (
	"context"
	"path/filepath"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/store"
)

// P2.3.3 global test: what the real recipient refuses for each channel,
// and that a binding that changed after the card was posted no longer
// matches the tap.
func TestGTOwnerRecipientRefusesAndRechecks(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at) VALUES
			(1, 'lark', 'devchat', 'app1', 'k', 't', 'ou_owner', 'oc_owner', 0),
			(2, 'dingtalk', 'devchat', 'app2', 'k', 't', 'staff', 'cid', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (1, 'kiro', '/x', '1', '/h', 'passed', 'passed', 'passed', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at) VALUES
			(1, 1, 1, 1, 'verified', 'active', 0), (2, 2, 1, 1, 'verified', 'active', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	reg := im.NewRegistry()
	lark := &shareAdapter{id: "lark"}
	ding := &shareAdapter{id: "dingtalk"}
	reg.Register(lark)
	reg.Register(ding)
	ctx := context.Background()
	lr, why := ownerRecipient(ctx, db, reg, 1, 1)
	if lr == nil {
		t.Fatal(why)
	}
	dr, why := ownerRecipient(ctx, db, reg, 2, 0)
	if dr == nil {
		t.Fatal(why)
	}
	for _, name := range []string{"id_rsa.png", ".env.png", "server.pem", "credentials.png", ".NETRC", "Login.P12"} {
		if lr.Refuse(name, "image/png") == "" || dr.Refuse(name, "image/png") == "" {
			t.Errorf("%s is not refused", name)
		}
	}
	if lr.Refuse("01-members.png", "image/png") != "" || lr.Refuse("03-flow.mp4", "video/mp4") != "" {
		t.Error("Lark refuses a screenshot or recording")
	}
	if dr.Refuse("01-members.png", "image/png") != "" || dr.Refuse("03-flow.mp4", "video/mp4") == "" || dr.Refuse("a.webm", "video/webm") == "" {
		t.Error("DingTalk takes the screenshot only")
	}
	// An SVG would go out as a file, never as an image.
	if attachmentKind("image/svg+xml") != im.AttachmentFile || attachmentKind("image/png") != im.AttachmentImage || attachmentKind("video/mp4") != im.AttachmentFile {
		t.Error("kinds")
	}
	// The line stops being verified (or loses its private chat) after the
	// card was posted: the very next tap sends nothing.
	for _, c := range []struct{ q, why string }{
		{"UPDATE setup_profile SET verify_state='unverified' WHERE binding_id=1", "完成本人验证"},
		{"UPDATE setup_profile SET verify_state='verified', effective=0 WHERE binding_id=1", "完成本人验证"},
		{"UPDATE setup_profile SET effective=1 WHERE binding_id=1; UPDATE binding SET owner_chat_id='' WHERE id=1", "完成本人验证"},
	} {
		if _, err := db.Exec(c.q); err != nil {
			t.Fatal(err)
		}
		if r, why := ownerRecipient(ctx, db, reg, 1, 1); r != nil {
			t.Errorf("%s: still a recipient", c.q)
		} else if why == "" {
			t.Errorf("%s: no reason", c.q)
		}
	}
	// The notification chat moved to the other binding: a tap from the old
	// one is not the notification chat any more.
	if r, why := ownerRecipient(ctx, db, reg, 2, 1); r != nil || why == "" {
		t.Errorf("a tap from the old binding: %v %q", r, why)
	}
	// The channel went away.
	reg2 := im.NewRegistry()
	if r, _ := ownerRecipient(ctx, db, reg2, 2, 0); r != nil {
		t.Error("a recipient without a channel")
	}
}
