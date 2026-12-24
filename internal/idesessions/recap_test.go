package idesessions

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// The /use reply says what the session was last doing: the owner's last
// request (without what AgentRelay added to a phone message, skipping
// AgentRelay's own prompts) and the last reply, each on one line.
func TestRecap(t *testing.T) {
	long := strings.Repeat("长", 300)
	for _, c := range []struct {
		name  string
		turns []Turn
		want  string
	}{
		{"empty", nil, ""},
		{"reply only", []Turn{{Assistant: "好"}}, "最后的回复：好"},
		{"plain", []Turn{{User: "旧的事", Assistant: "旧的回复"}, {User: "把按钮\n改成蓝色", Assistant: "**改好了**，见 `login.html`"}},
			"最近一个任务：把按钮 改成蓝色\n最后的回复：改好了，见 login.html"},
		{"answer, not the notes on the way", []Turn{{User: "发版", Assistant: "先跑测试。\n\n测试过了，开始打包。\n\n发好了，包在 dist/。", Last: "发好了，包在 dist/。"}},
			"最近一个任务：发版\n最后的回复：发好了，包在 dist/。"},
		{"approval continuation", []Turn{{User: "推送到远端", Assistant: "要先问你"}, {User: "用户已同意：git push。继续完成任务。", Assistant: "推好了"}},
			"最近一个任务：推送到远端\n最后的回复：推好了"},
		{"declined", []Turn{{User: "删掉 build", Assistant: "等你确认"}, {User: "用户没有同意：rm -rf build。", Assistant: "跳过了"}},
			"最近一个任务：删掉 build\n最后的回复：跳过了"},
		{"files", []Turn{{User: "看看这张图\n用户发来了文件：/x/inbox/a.png（只读）\n用户发来的文件没有收到：b.zip（太大）", Assistant: "看了"}},
			"最近一个任务：看看这张图\n最后的回复：看了"},
		{"handoff", []Turn{{User: "这是接着上一个会话做的新会话。……\n<<<\n笔记\n>>>\n\n用户这一轮的消息：\n继续发版", Assistant: "在发"}},
			"最近一个任务：继续发版\n最后的回复：在发"},
		{"old wording", []Turn{{User: "推送到远端", Assistant: "要先问你"}, {User: "主人已同意：git push。", Assistant: "推好了"}, {User: "这是接着上一个会话做的新会话。\n\n主人这一轮的消息：\n继续发版\n主人发来了文件：/x/a.png（只读）", Assistant: "在发"}},
			"最近一个任务：继续发版\n最后的回复：在发"},
		{"summary", []Turn{{User: "原会话没法直接续上，下面是……：\n【用户】旧\n【助手】旧答\n\n接着做登录页", Assistant: "好"}},
			"最近一个任务：接着做登录页\n最后的回复：好"},
		{"cut", []Turn{{User: long, Assistant: long}},
			"最近一个任务：" + long[:len("长")*maxRecapAsk] + "…\n最后的回复：" + long[:len("长")*maxRecapReply] + "…"},
	} {
		if got := recap(c.turns); got != c.want {
			t.Errorf("%s: recap\n%q, want\n%q", c.name, got, c.want)
		}
	}
}

// On a Codex line the recap comes from the thread's turns.
func TestUseCodexSaysLastTask(t *testing.T) {
	f := newFixture(t, task.Codex)
	f.codex.threads = []Thread{{ID: "thread-new", Name: "重构登录", Cwd: f.notes, Updated: f.clock.Now().Add(-time.Minute)}}
	f.codex.turns = map[string][]Turn{"thread-new": {{User: "拆出登录服务", Assistant: "拆好了，测试都过了"}}}
	f.send("/list")
	f.send("/use 1")
	if got := f.lastReply(); got != "已接手「重构登录」，#1。\n最近一个任务：拆出登录服务\n最后的回复：拆好了，测试都过了\n发消息接着做。" {
		t.Fatalf("/use reply %q", got)
	}
}
