package setup

import "testing"

// The 记录 page's 动作 column: audit targets in words.
func TestTargetText(t *testing.T) {
	for _, c := range []struct{ in, text, code, note string }{
		{"workspace", "文件夹里的文件", "", ""},
		{"credential:ssh", "凭据（ssh）", "", ""},
		{"agentrelay:data", "AgentRelay 的数据", "", ""},
		{"tool:execute_bash", "工具：执行命令", "", ""},
		{"tool:some_mcp_tool", "工具", "some_mcp_tool", ""},
		{"kind:odd", "认不出的动作", "odd", ""},
		{"git log", "运行", "git log", ""},
		{"git push", "运行", "git push", ""},
		{"rm: workspace", "运行", "rm", "文件夹里的文件"},
		{"cat: credential:aws", "运行", "cat", "凭据（aws）"},
		{"其他程序: outside", "运行其他程序", "", "文件夹以外的文件"},
		{"其他程序", "运行其他程序", "", ""},
		{"", "", "", ""},
	} {
		text, code, note := TargetText(c.in)
		if text != c.text || code != c.code || note != c.note {
			t.Errorf("%q: %q %q %q, want %q %q %q", c.in, text, code, note, c.text, c.code, c.note)
		}
	}
}
