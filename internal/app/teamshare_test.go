package app

import (
	"context"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/store"
)

type shareAdapter struct {
	im.Adapter
	id   im.ID
	sent []im.FileMessage
}

func (a *shareAdapter) ID() im.ID { return a.id }
func (a *shareAdapter) Download(context.Context, im.FileRequest) (io.ReadCloser, error) {
	return nil, im.ErrFileUnavailable
}
func (a *shareAdapter) SendFile(_ context.Context, m im.FileMessage) (im.MessageRef, error) {
	a.sent = append(a.sent, m)
	return im.MessageRef{ID: "m1"}, nil
}

type noFiles struct{ im.Adapter }

func (noFiles) ID() im.ID { return "dingtalk" }

// P2.3.3: a product version's files go only to the notification chat of a
// verified owner, and 重新发送原件 only from that chat; anything that
// cannot be confirmed sends nothing.
func TestOwnerRecipient(t *testing.T) {
	db, err := store.Open(filepath.Join(t.TempDir(), "a.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at) VALUES
			(1, 'lark', 'devchat', 'app1', 'k', 't', 'ou_owner', 'oc_owner', 0),
			(2, 'lark', 'devchat', 'app1', 'k', 't', 'ou_owner', '', 0),
			(3, 'dingtalk', 'devchat', 'app2', 'k', 't', 'staff', 'cid', 0),
			(4, 'lark', 'devchat', 'app1', 'k', 't', 'ou_owner', 'oc_owner2', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (1, 'kiro', '/x', '1', '/h', 'passed', 'passed', 'passed', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at) VALUES
			(1, 1, 1, 1, 'verified', 'active', 0), (2, 2, 1, 1, 'verified', 'active', 0), (3, 3, 1, 1, 'verified', 'active', 0),
			(4, 4, 1, 0, 'unverified', 'draft', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	reg := im.NewRegistry()
	lark := &shareAdapter{id: "lark"}
	reg.Register(lark)
	reg.Register(noFiles{})
	ctx := context.Background()
	for _, c := range []struct {
		notify, tap int64
		why         string
	}{
		{0, 0, "还没有设置"},
		{1, 4, "不是在接收通知的私聊里点的"},
		{2, 0, "没有完成本人验证"},
		{4, 0, "没有完成本人验证"},
		{3, 0, "发不了文件"},
		{9, 0, "确认不了"},
	} {
		if r, why := ownerRecipient(ctx, db, reg, c.notify, c.tap); r != nil || !strings.Contains(why, c.why) {
			t.Errorf("%d/%d: %v %q", c.notify, c.tap, r, why)
		}
	}
	r, why := ownerRecipient(ctx, db, reg, 1, 1)
	if r == nil {
		t.Fatal(why)
	}
	if err := r.Send(ctx, "02-invite.png", []byte("png"), "image/png"); err != nil {
		t.Fatal(err)
	}
	if err := r.Send(ctx, "03-flow.mp4", []byte("mp4"), "video/mp4"); err != nil {
		t.Fatal(err)
	}
	if len(lark.sent) != 2 || lark.sent[0].ChatID != "oc_owner" || lark.sent[0].Kind != im.AttachmentImage || lark.sent[1].Kind != im.AttachmentFile {
		t.Fatalf("sent %+v", lark.sent)
	}
	if r.Limit("image/png") <= 0 || r.Limit("video/mp4") < r.Limit("image/png") {
		t.Fatalf("limits %d %d", r.Limit("image/png"), r.Limit("video/mp4"))
	}
	if attachmentKind("image/svg+xml") != im.AttachmentFile {
		t.Fatal("svg as an image")
	}
}
