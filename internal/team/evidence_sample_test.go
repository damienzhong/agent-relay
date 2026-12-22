package team

import "testing"

// A report that echoes the package's sample row ("一项检查 | 实测通过 | 做了什么、
// 看到了什么") is not reporting that check: the row is never counted, and a
// table holding nothing else is skipped for the real one after it.
func TestParseEvidenceSampleRow(t *testing.T) {
	sample := "```\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 一项检查 | 实测通过 | 做了什么、看到了什么 |\n```\n"
	real := "\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 中文列名 | 未验证 | 缺 Excel |\n| 空数据 | 实测通过 | 表头 1 行 |\n"
	for _, c := range []struct {
		name, text string
		items      []string
		ok         bool
	}{
		{"sample echoed, then the real table", "## 报告格式\n\n" + sample + real, []string{"中文列名", "空数据"}, true},
		{"sample row inside the real table", "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 一项检查 | 实测通过 | 做了什么、看到了什么 |\n| 空数据 | 实测通过 | 表头 1 行 |\n", []string{"空数据"}, true},
		{"only the sample", sample, nil, false},
		{"a real check also called 一项检查", "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 一项检查 | 失败 | 抛异常 |\n", []string{"一项检查"}, true},
	} {
		got, _, ok := ParseEvidence(c.text)
		var items []string
		for _, ch := range got {
			items = append(items, ch.Item)
		}
		if len(items) != len(c.items) || (len(items) > 0 && ok != c.ok) {
			t.Errorf("%s: %v ok=%v, want %v ok=%v", c.name, items, ok, c.items, c.ok)
			continue
		}
		for i := range items {
			if items[i] != c.items[i] {
				t.Errorf("%s: %v, want %v", c.name, items, c.items)
			}
		}
		if c.items == nil && ok {
			t.Errorf("%s: a table of only the sample is a table (ok=%v)", c.name, ok)
		}
	}
}
