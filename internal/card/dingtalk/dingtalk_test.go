package dingtalk

import (
	"encoding/json"
	"testing"

	"agentrelay/internal/im"
)

func TestCardDataAndBodies(t *testing.T) {
	c := im.Card{Title: "做完了", Status: "done", Body: "**好了**", Footer: "#12 · 40 秒",
		Buttons: []im.Button{{Text: "放回我的文件夹", Callback: im.Callback{Object: im.CallbackTask, ID: "1", Round: "2", Option: im.OptionPutBack}}}}
	raw, err := CardData(c)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"config":{"autoLayout":true,"enableForward":true},"header":{"title":{"type":"text","text":"✅ 做完了"}},` +
		`"contents":[{"type":"markdown","text":"**好了**","id":"markdown_1"},{"type":"divider","id":"divider_1"},` +
		`{"type":"markdown","text":"#12 · 40 秒","id":"markdown_2"}]}`
	if string(raw) != want {
		t.Fatalf("cardData:\n%s\nwant:\n%s", raw, want)
	}
	send, err := SendBody("ding-robot", "staff-1", "biz-1", c)
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]any
	json.Unmarshal(send, &m)
	if m["cardTemplateId"] != "StandardCard" || m["cardBizId"] != "biz-1" || m["robotCode"] != "ding-robot" ||
		m["singleChatReceiver"] != `{"userId":"staff-1"}` || m["cardData"] != want || m["pullStrategy"] != false {
		t.Fatalf("send body %s", send)
	}
	update, _ := UpdateBody("biz-1", c)
	m = map[string]any{}
	json.Unmarshal(update, &m)
	if len(m) != 2 || m["cardBizId"] != "biz-1" || m["cardData"] != want {
		t.Fatalf("update body %s", update)
	}
	if n := Runes(c); n != len([]rune("**好了**"))+len([]rune("#12 · 40 秒")) {
		t.Fatalf("Runes = %d", n)
	}
}

func TestMarkdownKeepsLineBreaks(t *testing.T) {
	in := "第一行\n第二行\n\n新段\n```\ncode\nmore\n```\n末行"
	want := "第一行  \n第二行\n\n新段  \n```\ncode\nmore\n```\n末行"
	if got := Markdown(in); got != want {
		t.Fatalf("Markdown:\n%q\nwant:\n%q", got, want)
	}
	if got := Escape("a\nb\r\nc"); got != "a b c" {
		t.Fatalf("Escape = %q", got)
	}
}
