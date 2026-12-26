package peer

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"testing"
)

// rawCard builds a message of im/v1/messages as raw_card_content gives
// it: the card JSON in Lark's own form (tag + property), as a string in
// a string.
func rawCard(id string, at int64, template, title, subtitle, body string, buttons ...Button) map[string]any {
	txt := func(s string) map[string]any {
		return map[string]any{"tag": "plain_text", "property": map[string]any{"content": s}}
	}
	els := []any{map[string]any{"tag": "markdown", "property": map[string]any{"elements": []any{txt(body)}}}}
	for _, b := range buttons {
		els = append(els, map[string]any{"tag": "column_set", "property": map[string]any{"columns": []any{map[string]any{"tag": "column",
			"property": map[string]any{"elements": []any{map[string]any{"tag": "button",
				"property": map[string]any{"disabled": b.Disabled, "text": txt(b.Text), "actions": []any{map[string]any{"action": map[string]any{"value": ""}}}}}}}}}}})
	}
	h := map[string]any{"template": template, "title": txt(title)}
	if subtitle != "" {
		h["subtitle"] = txt(subtitle)
	}
	card, _ := json.Marshal(map[string]any{"header": map[string]any{"tag": "card_header", "property": h}, "body": map[string]any{"tag": "body", "property": map[string]any{"elements": els}}, "schema": "2.0"})
	content, _ := json.Marshal(map[string]any{"json_card": string(card), "card_schema": 2})
	return map[string]any{"message_id": id, "chat_id": "oc_peer_chat_1", "msg_type": "interactive", "create_time": jsonNum(at), "deleted": false,
		"sender": map[string]any{"sender_type": "app"}, "body": map[string]any{"content": string(content)}}
}

func jsonNum(n int64) string { b, _ := json.Marshal(n); return string(b) }

type fakeCLI struct {
	calls [][]string
	out   map[string]string // the first two args (or the path) → output
	err   error
}

func (f *fakeCLI) run(_ context.Context, args ...string) ([]byte, error) {
	f.calls = append(f.calls, args)
	key := strings.Join(args[:2], " ")
	if args[0] == "api" {
		key = args[2]
	}
	if o, ok := f.out[key]; ok {
		return []byte(o), f.err
	}
	return []byte(`{"ok":true,"data":{}}`), f.err
}

func envelope(t *testing.T, items ...map[string]any) string {
	t.Helper()
	b, err := json.Marshal(map[string]any{"code": 0, "msg": "success", "data": map[string]any{"items": items, "has_more": false}})
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// Cards reads the bot's cards (title, subtitle, header color, text and
// buttons) newest first; the owner's own messages and texts are skipped.
// Waiting keeps the orange ones, one per notice.
func TestCardsAndWaiting(t *testing.T) {
	own := map[string]any{"message_id": "om_mine_1", "msg_type": "text", "create_time": "5", "sender": map[string]any{"sender_type": "user"}, "body": map[string]any{"content": `{"text":"/status"}`}}
	f := &fakeCLI{out: map[string]string{"/open-apis/im/v1/messages": envelope(t,
		rawCard("om_ask_1", 300, "orange", "等你选做法", "#13 · 梳理目录", "梳理好了：6 类。", Button{Text: "按 A 做"}, Button{Text: "按 B 做"}, Button{Text: "先不汇总", Disabled: true}),
		own,
		rawCard("om_done_1", 200, "green", "已完成｜打 tag", "#3 · 排查", "tag 打好了", Button{Text: "在这个会话里继续"}),
		rawCard("om_site_2", 150, "orange", "工作站点要重新登录", "", "stabledb 的登录失效了"),
		rawCard("om_site_1", 100, "orange", "工作站点要重新登录", "", "stabledb 的登录失效了"),
		rawCard("om_old_1", 50, "grey", "已选做法", "", "你选了按 A 做"),
	)}}
	cards, err := Client{Run: f.run}.Cards(context.Background(), "oc_peer_chat_1", 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(cards) != 5 || cards[0].MessageID != "om_ask_1" || cards[4].MessageID != "om_old_1" {
		t.Fatalf("cards %+v", cards)
	}
	c := cards[0]
	want := Card{MessageID: "om_ask_1", ChatID: "oc_peer_chat_1", Title: "等你选做法", Subtitle: "#13 · 梳理目录", Template: "orange", Body: "梳理好了：6 类。", At: 300,
		Buttons: []Button{{Text: "按 A 做"}, {Text: "按 B 做"}, {Text: "先不汇总", Disabled: true}}}
	if !reflect.DeepEqual(c, want) {
		t.Fatalf("card\n%+v\nwant\n%+v", c, want)
	}
	if !c.Tappable("按 B 做") || c.Tappable("先不汇总") || c.Tappable("按 C 做") {
		t.Error("Tappable")
	}
	w := Waiting(cards)
	if len(w) != 2 || w[0].MessageID != "om_ask_1" || w[1].MessageID != "om_site_2" {
		t.Fatalf("waiting %+v", w)
	}
	got := f.calls[0]
	if got[0] != "api" || got[1] != "GET" || !strings.Contains(strings.Join(got, " "), `"card_msg_content_type":"raw_card_content"`) || !strings.Contains(strings.Join(got, " "), "--as user") {
		t.Errorf("call %q", got)
	}
}

// Bots lists the owner's chats with bots someone made, without this
// computer's own; Lark's assistants (no owner) and people are left out.
func TestBots(t *testing.T) {
	f := &fakeCLI{out: map[string]string{"im +chat-list": `{"ok":true,"data":{"chats":[
		{"chat_id":"oc_mine","name":"lark-doc-cli","owner_id":"ou_me","p2p_target_type":"bot"},
		{"chat_id":"oc_peer","name":"kiro-assistant","owner_id":"ou_me","p2p_target_type":"bot"},
		{"chat_id":"oc_cal","name":"Calendar Assistant","p2p_target_type":"bot"},
		{"chat_id":"oc_amy","name":"Amy","owner_id":"ou_amy","p2p_target_type":"user"}],"has_more":false}}`}}
	bots, err := Client{Run: f.run}.Bots(context.Background(), "oc_mine")
	if err != nil || !reflect.DeepEqual(bots, []Bot{{ChatID: "oc_peer", Name: "kiro-assistant"}}) {
		t.Fatalf("%+v %v", bots, err)
	}
}

// Reply and Send go as the owner; IDs that are no Lark IDs are refused
// before lark-cli runs.
func TestReplyAndSend(t *testing.T) {
	f := &fakeCLI{}
	c := Client{Run: f.run}
	if err := c.Reply(context.Background(), "om_ask_1", TapText("按 B 做")); err != nil {
		t.Fatal(err)
	}
	if err := c.Send(context.Background(), "oc_peer_chat_1", "/status"); err != nil {
		t.Fatal(err)
	}
	want := [][]string{{"im", "+messages-reply", "--as", "user", "--message-id", "om_ask_1", "--text", "点了「按 B 做」", "--format", "json"},
		{"im", "+messages-send", "--as", "user", "--chat-id", "oc_peer_chat_1", "--text", "/status", "--format", "json"}}
	if !reflect.DeepEqual(f.calls, want) {
		t.Fatalf("calls %q", f.calls)
	}
	for _, id := range []string{"--help", "om_", "om_a b", "../x", "ou_someone"} {
		if c.Reply(context.Background(), id, "x") == nil || c.Send(context.Background(), id, "x") == nil {
			t.Errorf("%q was accepted", id)
		}
	}
	if len(f.calls) != 2 {
		t.Errorf("lark-cli ran for a bad ID: %q", f.calls[2:])
	}
}

// lark-cli's failures come back in the owner's words: a missing scope, an
// expired login, no lark-cli, and Lark refusing.
func TestErrors(t *testing.T) {
	cases := []struct {
		out  string
		err  error
		kind string
		has  string
	}{
		{`{"ok":false,"error":{"type":"authorization","subtype":"missing_scope","message":"missing","missing_scopes":["im:chat:read"]}}`, errors.New("exit 1"), "scope", "im:chat:read"},
		{`{"ok":false,"error":{"type":"authorization","subtype":"missing_scope","message":"missing","missing_scopes":["im:chat:read"]}}`, errors.New("exit 1"), "scope", `lark-cli auth login --scope "` + Scopes + `"`},
		{`{"ok":false,"error":{"type":"authorization","subtype":"token_expired","message":"expired"}}`, errors.New("exit 1"), "login", "重新登录"},
		{`{"code":230002,"msg":"bot not in chat","data":{}}`, nil, "lark", "没有接受"},
		{"", errors.New("boom"), "lark", "没跑成"},
	}
	for _, c := range cases {
		f := &fakeCLI{out: map[string]string{"/open-apis/im/v1/messages": c.out}, err: c.err}
		_, err := Client{Run: f.run}.Cards(context.Background(), "oc_peer_chat_1", 10)
		var e *Error
		if !errors.As(err, &e) || e.Kind != c.kind || !strings.Contains(e.Text, c.has) {
			t.Errorf("%s: %v", c.out, err)
		}
	}
	var e *Error
	if _, err := (Client{}).Cards(context.Background(), "oc_x1", 1); !errors.As(err, &e) || e.Kind != "nocli" {
		t.Errorf("no runner: %v", err)
	}
}

func TestValidButton(t *testing.T) {
	for s, ok := range map[string]bool{"按 A 做": true, "": false, "a「b": false, "a\nb": false, strings.Repeat("长", 41): false, strings.Repeat("长", 40): true} {
		if ValidButton(s) != ok {
			t.Errorf("%q", s)
		}
	}
}
