package setup

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"
)

// fakeLark answers lark-cli as the owner: the owner's private chats with
// bots, the other bot's chat (cards) and one card by ID; it records what
// was sent.
type fakeLark struct {
	mu    sync.Mutex
	cards map[string]map[string]any // message ID → message
	order []string
	sent  [][]string
	fail  string // a JSON envelope every call answers instead
}

func newFakeLark() *fakeLark { return &fakeLark{cards: map[string]map[string]any{}} }

func (f *fakeLark) card(id, chat, template, title string, buttons ...string) {
	txt := func(s string) map[string]any {
		return map[string]any{"tag": "plain_text", "property": map[string]any{"content": s}}
	}
	els := []any{txt("交上来了：" + title)}
	for _, b := range buttons {
		els = append(els, map[string]any{"tag": "button", "property": map[string]any{"text": txt(b)}})
	}
	card, _ := json.Marshal(map[string]any{"header": map[string]any{"property": map[string]any{"template": template, "title": txt(title)}},
		"body": map[string]any{"property": map[string]any{"elements": els}}})
	content, _ := json.Marshal(map[string]any{"json_card": string(card)})
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cards[id] = map[string]any{"message_id": id, "chat_id": chat, "msg_type": "interactive", "create_time": "100",
		"sender": map[string]any{"sender_type": "app"}, "body": map[string]any{"content": string(content)}}
	f.order = append([]string{id}, f.order...)
}

func (f *fakeLark) run(_ context.Context, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.fail != "" {
		return []byte(f.fail), errors.New("exit status 1")
	}
	items := func(ids ...string) []byte {
		var out []any
		for _, id := range ids {
			if m, ok := f.cards[id]; ok {
				out = append(out, m)
			}
		}
		b, _ := json.Marshal(map[string]any{"code": 0, "data": map[string]any{"items": out}})
		return b
	}
	switch {
	case args[0] == "im" && args[1] == "+chat-list":
		return []byte(`{"ok":true,"data":{"chats":[
			{"chat_id":"oc_own_chat","name":"this-computer-bot","owner_id":"ou_me","p2p_target_type":"bot"},
			{"chat_id":"oc_peer_chat","name":"company-bot","owner_id":"ou_me","p2p_target_type":"bot"}]}}`), nil
	case args[0] == "api" && args[2] == "/open-apis/im/v1/messages":
		return items(f.order...), nil
	case args[0] == "api" && strings.HasPrefix(args[2], "/open-apis/im/v1/messages/"):
		return items(strings.TrimPrefix(args[2], "/open-apis/im/v1/messages/")), nil
	case args[0] == "im" && (args[1] == "+messages-reply" || args[1] == "+messages-send"):
		f.sent = append(f.sent, args)
		return []byte(`{"ok":true,"data":{"message_id":"om_sent"}}`), nil
	}
	return nil, errors.New("unexpected lark-cli call " + strings.Join(args, " "))
}

func peerFixture(t *testing.T) (*fixture, *fakeLark) {
	t.Helper()
	lk := newFakeLark()
	f := newFixture(t, func(f *fixture) { f.cfg.Peer = lk.run })
	if _, err := f.db.Exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at)
		VALUES (31, 'lark', 'feishu', 'cli_own', 'ref', 'tenant', 'ou_me', 'oc_own_chat', 0)`); err != nil {
		t.Fatal(err)
	}
	return f, lk
}

// 另一台电脑: connect it by its bot (never this computer's own), read the
// cards it waits on, tap a button of one (a reply 「点了「…」」 as the
// owner), say something to it, disconnect.
func TestPeerConnectReadTap(t *testing.T) {
	f, lk := peerFixture(t)
	ctx := context.Background()
	if v := f.svc.Peer(ctx, false); v.Set || len(v.Items) != 0 {
		t.Fatalf("before connecting: %+v", v)
	}
	bots := f.svc.PeerBots(ctx).Bots
	if len(bots) != 1 || bots[0].ChatID != "oc_peer_chat" {
		t.Fatalf("bots %+v", bots)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "connect", ChatID: "oc_own_chat"}); err == nil {
		t.Fatal("connected to this computer's own bot")
	}
	lk.card("om_done", "oc_peer_chat", "green", "已完成")
	lk.card("om_ask", "oc_peer_chat", "orange", "等你选做法", "按 A 做", "按 B 做")
	v, err := f.svc.PeerDo(ctx, PeerRequest{Op: "connect", ChatID: "oc_peer_chat", Name: " 公司 电脑 "})
	if err != nil || !v.Set || v.Name != "公司 电脑" || v.Bot != "company-bot" || len(v.Items) != 1 || v.Items[0].MessageID != "om_ask" {
		t.Fatalf("connect: %+v %v", v, err)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "om_ask", Button: "按 C 做"}); err == nil {
		t.Fatal("tapped a button the card does not have")
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "om_done", Button: "按 A 做"}); err == nil {
		t.Fatal("tapped a card that waits on nothing")
	}
	lk.card("om_other", "oc_someone_else", "orange", "别人的", "按 A 做")
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "om_other", Button: "按 A 做"}); err == nil {
		t.Fatal("tapped a card of another chat")
	}
	if len(lk.sent) != 0 {
		t.Fatalf("sent %q", lk.sent)
	}
	if v, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "om_ask", Button: "按 B 做"}); err != nil || !strings.Contains(v.Notice, "按 B 做") {
		t.Fatalf("tap: %+v %v", v, err)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "say", MessageID: "om_ask", Text: "  worktree 先别动  "}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "say", Text: "/status"}); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"im +messages-reply --as user --message-id om_ask --text 点了「按 B 做」 --format json",
		"im +messages-reply --as user --message-id om_ask --text worktree 先别动 --format json",
		"im +messages-send --as user --chat-id oc_peer_chat --text /status --format json",
	}
	if len(lk.sent) != len(want) {
		t.Fatalf("sent %q", lk.sent)
	}
	for i, w := range want {
		if got := strings.Join(lk.sent[i], " "); got != w {
			t.Errorf("sent %d = %q, want %q", i, got, w)
		}
	}
	// It stays connected across a restart; disconnecting forgets it.
	f.reopen()
	if v := f.svc.Peer(ctx, false); !v.Set || v.Name != "公司 电脑" {
		t.Fatalf("after a restart: %+v", v)
	}
	if v, err := f.svc.PeerDo(ctx, PeerRequest{Op: "disconnect"}); err != nil || v.Set {
		t.Fatalf("disconnect: %+v %v", v, err)
	}
	if v := f.svc.Peer(ctx, false); v.Set {
		t.Fatalf("after disconnecting: %+v", v)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "say", Text: "x"}); err == nil {
		t.Fatal("said something without a peer")
	}
}

// When lark-cli cannot read the chat, the view says why in the owner's
// words; the cards come back when it can again.
func TestPeerErrors(t *testing.T) {
	f, lk := peerFixture(t)
	ctx := context.Background()
	lk.card("om_ask", "oc_peer_chat", "orange", "等你选做法", "按 A 做")
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "connect", ChatID: "oc_peer_chat"}); err != nil {
		t.Fatal(err)
	}
	lk.mu.Lock()
	lk.fail = `{"ok":false,"error":{"type":"authorization","subtype":"missing_scope","message":"missing","missing_scopes":["im:message.p2p_msg:get_as_user"]}}`
	lk.mu.Unlock()
	v := f.svc.Peer(ctx, true)
	if v.Kind != "scope" || !strings.Contains(v.Error, "im:message.p2p_msg:get_as_user") || len(v.Items) != 0 {
		t.Fatalf("missing scope: %+v", v)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "om_ask", Button: "按 A 做"}); err == nil {
		t.Fatal("tapped while lark-cli fails")
	}
	lk.mu.Lock()
	lk.fail = ""
	lk.mu.Unlock()
	if v := f.svc.Peer(ctx, true); v.Error != "" || len(v.Items) != 1 {
		t.Fatalf("again: %+v", v)
	}
	if _, err := f.svc.PeerDo(ctx, PeerRequest{Op: "tap", MessageID: "--help", Button: "按 A 做"}); err == nil {
		t.Fatal("a message ID that is no Lark ID went through")
	}
}
