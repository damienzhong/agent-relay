package lark

import (
	"encoding/json"
	"strings"
	"testing"

	"agentrelay/internal/im"
)

func TestCardIsJSON2SharedCard(t *testing.T) {
	c := im.Card{Title: "做完了", Status: "done", Body: "**好了**", Footer: "#12 · 40 秒", Buttons: []im.Button{
		{Text: "同意", Primary: true, Callback: im.Callback{Object: im.CallbackApproval, ID: "3", Option: im.OptionApprove}},
		{Text: "不同意", Disabled: true, Callback: im.Callback{Object: im.CallbackApproval, ID: "3", Option: im.OptionDecline}},
	}}
	raw, err := Card(c)
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	if err := json.Unmarshal(raw, &got); err != nil {
		t.Fatal(err)
	}
	if got["schema"] != "2.0" || got["config"].(map[string]any)["update_multi"] != true {
		t.Fatalf("not a JSON 2.0 shared card: %s", raw)
	}
	head := got["header"].(map[string]any)
	if head["template"] != "green" || head["title"].(map[string]any)["content"] != "做完了" {
		t.Fatalf("header %v", head)
	}
	els := got["body"].(map[string]any)["elements"].([]any)
	if len(els) != 4 || els[0].(map[string]any)["tag"] != "markdown" || els[1].(map[string]any)["tag"] != "column_set" ||
		els[2].(map[string]any)["tag"] != "hr" {
		t.Fatalf("elements %s", raw)
	}
	foot := els[3].(map[string]any)
	if foot["text_size"] != "notation" || foot["content"] != "#12 · 40 秒" {
		t.Fatalf("footer %v", foot)
	}
	b := els[1].(map[string]any)["columns"].([]any)[1].(map[string]any)["elements"].([]any)[0].(map[string]any)
	if b["disabled"] != true || b["type"] != "default" {
		t.Fatalf("disabled button %v", b)
	}
	if strings.Contains(string(raw), `\u003c`) {
		t.Fatalf("HTML-escaped: %s", raw)
	}
}

func TestBodiesAndSizes(t *testing.T) {
	c := im.Card{Title: "t", Body: `引号"和反斜杠\还有<尖括号>` + "\n第二行"}
	create, err := CreateBody("oc_chat", "uuid-1", c)
	if err != nil {
		t.Fatal(err)
	}
	var body struct {
		ReceiveID, MsgType, Content, UUID string `json:"-"`
	}
	var m map[string]string
	if err := json.Unmarshal(create, &m); err != nil {
		t.Fatal(err)
	}
	if m["receive_id"] != "oc_chat" || m["msg_type"] != "interactive" || m["uuid"] != "uuid-1" {
		t.Fatalf("create body %s", create)
	}
	var inner map[string]any
	if err := json.Unmarshal([]byte(m["content"]), &inner); err != nil || inner["schema"] != "2.0" {
		t.Fatalf("content is not the card: %v", err)
	}
	_ = body
	reply, _ := ReplyBody("uuid-1", c)
	patch, _ := PatchBody(c)
	if !(len(patch) < len(reply) && len(reply) < len(create)) {
		t.Fatalf("sizes patch %d reply %d create %d", len(patch), len(reply), len(create))
	}
	if n, _ := BodySize("oc_chat", "uuid-1", c); n != len(create) {
		t.Fatalf("BodySize %d, want %d", n, len(create))
	}
	// TextCost is what a text adds to the body, exactly.
	extra := strings.Repeat(`"\<中`, 50) + "\n"
	c2 := c
	c2.Body += extra
	create2, _ := CreateBody("oc_chat", "uuid-1", c2)
	if got := len(create2) - len(create); got != TextCost(extra) {
		t.Fatalf("TextCost %d, body grew %d", TextCost(extra), got)
	}
	resp, err := CallbackResponse(c, "已同意")
	if err != nil {
		t.Fatal(err)
	}
	var r map[string]any
	json.Unmarshal(resp, &r)
	if r["card"].(map[string]any)["type"] != "raw" || r["toast"].(map[string]any)["content"] != "已同意" {
		t.Fatalf("callback response %s", resp)
	}
}

// Button values carry only the object ID and the option (design「按钮回
// 调」), and parse back only in exactly those shapes.
func TestValues(t *testing.T) {
	cases := []struct {
		cb   im.Callback
		want map[string]string
	}{
		{im.Callback{Object: im.CallbackApproval, ID: "7", Option: im.OptionApprove}, map[string]string{"approval_id": "7", "decision": "approve"}},
		{im.Callback{Object: im.CallbackApproval, ID: "7", Option: im.OptionDecline}, map[string]string{"approval_id": "7", "decision": "decline"}},
		{im.Callback{Object: im.CallbackTask, ID: "3", Option: im.OptionStop}, map[string]string{"task_id": "3", "action": "stop"}},
		{im.Callback{Object: im.CallbackVerify, ID: "v-1"}, map[string]string{"verify_id": "v-1"}},
		{im.Callback{Object: im.CallbackSession, ID: "sess-a"}, map[string]string{"session_id": "sess-a"}},
		{im.Callback{Object: im.CallbackWorkspace, ID: "12"}, map[string]string{"workspace_id": "12"}},
		{im.Callback{Object: im.CallbackTask, ID: "3", Option: im.OptionContinue}, map[string]string{"task_id": "3", "action": "continue"}},
		{im.Callback{Object: im.CallbackNotice, ID: "40"}, map[string]string{"notice_id": "40"}},
	}
	for _, c := range cases {
		got, err := Value(c.cb)
		if err != nil {
			t.Fatal(err)
		}
		if len(got) != len(c.want) {
			t.Fatalf("%+v: %v", c.cb, got)
		}
		in := map[string]any{}
		for k, v := range c.want {
			if got[k] != v {
				t.Fatalf("%+v: %v, want %v", c.cb, got, c.want)
			}
			in[k] = v
		}
		back, err := ParseValue(in)
		if err != nil {
			t.Fatalf("%v: %v", in, err)
		}
		if again, _ := Value(back); len(again) != len(got) {
			t.Fatalf("%v round-trips to %+v", in, back)
		}
	}
	for _, bad := range []map[string]any{
		{"approval_id": "7", "decision": "approve", "extra": "x"},
		{"approval_id": "7", "decision": "maybe"},
		{"task_id": "3", "action": "put_back"},
		{"task_id": "3", "round_id": "9", "action": "put_back"}, // the put-back buttons of cards sent before task 23
		{"put_back_id": "5", "choice": "mine"},
		{"task_id": "3", "round_id": "9", "action": "stop", "x": "1"},
		{"put_back_id": "5"},
		{"verify_id": ""},
		{"approval_id": map[string]any{}, "decision": "approve"},
		// task 28: one key each, a positive workspace ID, a bounded session ID
		{"session_id": "sess-a", "action": "use"},
		{"session_id": strings.Repeat("s", MaxSessionID+1)},
		{"session_id": ""},
		{"workspace_id": "0"},
		{"workspace_id": "-2"},
		{"workspace_id": "02"},
		{"workspace_id": "2 OR 1"},
		{"workspace_id": "2", "session_id": "sess-a"},
		// task 29
		{"task_id": "3", "action": "continue", "x": "1"},
		{"task_id": "3", "action": "resume"},
		{"notice_id": "0"},
		{"notice_id": "sess-a"},
		{"notice_id": "4", "task_id": "3"},
	} {
		if _, err := ParseValue(bad); err == nil {
			t.Errorf("%v parsed", bad)
		}
	}
	if v, err := ParseValue(map[string]any{"approval_id": float64(7), "decision": "approve"}); err != nil || v.ID != "7" {
		t.Errorf("a numeric ID: %+v %v", v, err)
	}
	if _, err := Value(im.Callback{Object: im.CallbackTask, ID: "3", Option: "put_back"}); err == nil {
		t.Error("a put-back value")
	}
}

func TestEscapeAndMarkdown(t *testing.T) {
	if got := Escape("a_b*c <at id=all> :OK: [x](y)\n2"); got != "a&#95;b&#42;c &#60;at id=all&#62; &#58;OK&#58; &#91;x&#93;&#40;y&#41; 2" {
		t.Fatalf("Escape = %q", got)
	}
	in := "看 <at id=all></at> 和 <font color='red'>x</font>，a < b，`<code>` 不变\n```html\n<b>代码</b>\n```\n</link>"
	want := "看 &#60;at id=all>&#60;/at> 和 &#60;font color='red'>x&#60;/font>，a < b，`<code>` 不变\n```html\n<b>代码</b>\n```\n&#60;/link>"
	if got := Markdown(in); got != want {
		t.Fatalf("Markdown:\n%s\nwant:\n%s", got, want)
	}
	if OpensFence("   ```go") != "```" || OpensFence("    ```") != "" || OpensFence("``x`") != "" || OpensFence("~~~~") != "~~~~" {
		t.Fatal("OpensFence")
	}
	if !ClosesFence("```", "```") || ClosesFence("``", "```") || !ClosesFence("~~~~~ ", "~~~~") || ClosesFence("```x", "```") {
		t.Fatal("ClosesFence")
	}
}
