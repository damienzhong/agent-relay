package app

import (
	"strings"
	"testing"

	"agentrelay/internal/confchange"
	"agentrelay/internal/scheduler"
)

// 手机卡片：等你批有两个按钮、写着只动这个文件；自动合进的能撤回；没合进的写卡在哪、能重做。
func TestConfigCard(t *testing.T) {
	c := confchange.Change{Code: "C-2", Team: "骑牛记账本", Shown: "huiying/AGENTS.md", BaseName: "main", State: confchange.Waiting, Added: 1,
		Diff: []confchange.Line{{Op: "+", Text: "- 先拷签名"}}}
	if title, body, n := configCard(c); title != "配置改动等你批准" || n != scheduler.ConfigWaiting || !strings.Contains(body, "+ - 先拷签名") || !strings.Contains(body, "只动这个文件") {
		t.Fatalf("%s %s %d", title, body, n)
	}
	c.State, c.Auto, c.PR = confchange.Merged, true, "https://github.com/me/x/pull/3"
	if title, _, n := configCard(c); title != "配置改动自动合进 main 了" || n != scheduler.ConfigUndo {
		t.Fatalf("%s %d", title, n)
	}
	c.Auto = false
	if title, _, n := configCard(c); title != "已合进 main" || n != 0 {
		t.Fatalf("%s %d", title, n)
	}
	c.State, c.Problem = confchange.Failed, "推分支没成功"
	if title, body, n := configCard(c); n != scheduler.ConfigFailed || !strings.Contains(body, "推分支没成功") || !strings.Contains(title, "停下") {
		t.Fatalf("%s %s %d", title, body, n)
	}
}
