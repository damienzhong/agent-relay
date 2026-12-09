package card

import (
	"strings"
	"testing"
)

// The reply's markdown follows kiro-bridge's format_md: quotes dropped,
// headings demoted to ####, and tables from the fifth on shown as code.
func TestCleanMarkdownFollowsTheBridge(t *testing.T) {
	table := "| a | b |\n| --- | --- |\n| 1 | 2 |\n"
	in := "「标题」说明\n# 大标题\n## 中标题\n### 小标题\n```\n# 代码里的井号\n```\n" +
		table + table + table + table + table
	got := cleanMarkdown(in)
	for _, want := range []string{"标题说明", "#### 大标题", "#### 中标题", "#### 小标题", "# 代码里的井号"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Contains(got, "「") || strings.Contains(got, "\n# 大标题") {
		t.Errorf("not cleaned:\n%s", got)
	}
	lines := strings.Split(got, "\n")
	fenced := 0
	for i, l := range lines {
		if l == "```" && i+1 < len(lines) && strings.HasPrefix(lines[i+1], "| a") {
			fenced++
		}
	}
	if fenced != 1 {
		t.Errorf("%d tables fenced, want 1 (the fifth):\n%s", fenced, got)
	}
}
