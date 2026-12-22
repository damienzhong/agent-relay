package team

import (
	"os"
	"strings"
	"testing"
)

// The two real handoff notes of the first trial run (copied as they are):
// r1 lists its deliverables under 「交付物：」, r2 repeats 「交付物：」 on
// every line. Each item is whole: not split at its commas or 顿号, its *
// and backticks kept.
func TestParseNoteTrialNotes(t *testing.T) {
	read := func(name string) Note {
		t.Helper()
		b, err := os.ReadFile("testdata/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return ParseNote(string(b))
	}
	r1 := read("note-policy-ancestor-r1.md")
	if r1.Source != "PR #72" || r1.Version != "d7214320e0be1076658476077ed1cd4b68df6d7d" || r1.Round != 1 || len(r1.Missing) != 0 || len(r1.Warnings) != 0 {
		t.Fatalf("r1 %+v", r1)
	}
	if len(r1.Deliverables) != 4 || !strings.HasPrefix(r1.Deliverables[0], "普通任务（手机派活）：删除工作区的上级文件夹（按主人 2026-12-21 的决定，也包括删工作区本身）、用 git 清掉其他仓库的改动，") ||
		!strings.HasPrefix(r1.Deliverables[3], "测试：覆盖绝对路径、相对路径、`~` 写法、带尾斜杠、软链接；") {
		t.Fatalf("r1 deliverables %q", r1.Deliverables)
	}
	r2 := read("note-policy-ancestor-r2.md")
	if r2.Version != "8600211f82e4f9cf824c4100d6cf5616e6b5e425" || r2.Round != 2 || len(r2.Missing) != 0 || len(r2.Warnings) != 0 {
		t.Fatalf("r2 %+v", r2)
	}
	if len(r2.Deliverables) != 4 || !strings.Contains(r2.Deliverables[0], "（例如 rm -rf ../*、rm -rf ../a*、cd .. && rm -rf app*、rm -rf ~/*、rm -rf <上级>/*）") ||
		!strings.HasSuffix(r2.Deliverables[0], "工作区里面的通配符（rm -rf ./build/*、rm -rf ./*）行为不变；补测试") ||
		!strings.HasPrefix(r2.Deliverables[1], "P2 ") || !strings.HasPrefix(r2.Deliverables[2], "P3 ") || r2.Deliverables[3] != "第 1 轮已通过的四条和三条补充决定保持不变" {
		t.Fatalf("r2 deliverables %q", r2.Deliverables)
	}
}

// List forms under 「交付物：」 and a 交付物 heading; a long item is cut and
// told, never shortened silently; past 20 items the rest are told.
func TestParseNoteDeliverables(t *testing.T) {
	for _, c := range []struct {
		name, text string
		want       []string
	}{
		{"numbered", "交付物：\n1. 接口，含分页\n2) 文档；含截图\n3、`*` 保留\n\n轮次：2\n- 不是交付物\n", []string{"接口，含分页", "文档；含截图", "`*` 保留"}},
		{"dashes and stars", "**交付物**：\n- a、b\n* `x*y`\n+ c\n• d\n", []string{"a、b", "`x*y`", "c", "d"}},
		{"repeated lines", "交付物：一，二\n交付物：三；四\n验收依据：x\n交付物：五 *\n", []string{"一，二", "三；四", "五 *"}},
		{"heading", "## 交付物\n\n1. 第一项\n2. 2026 年的第二项\n\n正文\n- 别的列表\n", []string{"第一项", "2026 年的第二项"}},
		{"one line", "- 交付物：接口、文档\n", []string{"接口、文档"}},
		{"prose naming 交付物", "交付物：\n1. 甲\n\n正文\n- 交付物的写法：列表或多行\n交付物清单：乙\n", []string{"甲"}},
		// Sub-items join the item above with 「；」, at any depth.
		{"sub-items", "交付物：\n1. a\n   - sub1\n   - sub2\n2. b\n", []string{"a；sub1；sub2", "b"}},
		{"sub-items in a tab and deeper", "交付物：\n- a\n\t* x，y\n\t\t1. z\n- b\n  - c\n\n- d\n", []string{"a；x，y；z", "b；c", "d"}},
		{"indented list", "交付物：\n  1. a\n     - s\n  2. b\n1. c\n", []string{"a；s", "b", "c"}},
		{"under a heading", "## 交付物\n\n- 甲\n    1. 乙\n- 丙\n", []string{"甲；乙", "丙"}},
		{"not after the list", "交付物：\n1. a\n\n正文\n  - 别的\n", []string{"a"}},
		// Full-width spaces indent like spaces; nothing after them is lost.
		{"full-width indent", "交付物：\n1. a\n\u3000\u3000- sub\n2. b\n\u3000\u3000\u3000\u3000- deep\n3. c\n", []string{"a；sub", "b；deep", "c"}},
		{"full-width list", "交付物：\n\u3000\u30001. a\n\u3000\u30002. b\n", []string{"a", "b"}},
		// An indented line under an item continues it.
		{"continued", "交付物：\n1. 导出报表时\n   保留中文列名\n2. Export keeps\n   the header\n3. c\n", []string{"导出报表时保留中文列名", "Export keeps the header", "c"}},
		{"continued after a blank line", "交付物：\n- a\n\n  续行\n- b\n", []string{"a续行", "b"}},
		{"a field ends the list", "交付物：\n1. a\n轮次：2\n- 不是交付物\n", []string{"a"}},
	} {
		n := ParseNote(c.text)
		if strings.Join(n.Deliverables, "|") != strings.Join(c.want, "|") || len(n.Warnings) != 0 {
			t.Errorf("%s: %q %q, want %q", c.name, n.Deliverables, n.Warnings, c.want)
		}
	}
	long := strings.Repeat("长", 250)
	n := ParseNote("交付物：\n1. " + long + "\n2. 短\n")
	if len(n.Deliverables) != 2 || len([]rune(n.Deliverables[0])) != 200 || !strings.HasSuffix(n.Deliverables[0], "…") || n.Deliverables[1] != "短" ||
		len(n.Warnings) != 1 || !strings.Contains(n.Warnings[0], "第 1 项") || !strings.Contains(n.Warnings[0], "200") {
		t.Fatalf("long %q %q", n.Deliverables, n.Warnings)
	}
	// Joined past 200 characters: cut and marked once, like one long item.
	n = ParseNote("交付物：\n1. 短\n2. " + strings.Repeat("长", 150) + "\n   - " + strings.Repeat("子", 60) + "\n   - 再一条\n3. 末\n")
	if len(n.Deliverables) != 3 || n.Deliverables[0] != "短" || len([]rune(n.Deliverables[1])) != 200 || !strings.HasSuffix(n.Deliverables[1], "…") ||
		!strings.Contains(n.Deliverables[1], "；子") || n.Deliverables[2] != "末" || len(n.Warnings) != 1 || !strings.Contains(n.Warnings[0], "第 2 项") {
		t.Fatalf("long joined %q %q", n.Deliverables, n.Warnings)
	}
	// A line right under an item without indent: taken as its
	// continuation (nothing dropped), and told.
	n = ParseNote("交付物：\n1. 导出报表\n时保留中文列名\n2. 第二项\n")
	if strings.Join(n.Deliverables, "|") != "导出报表时保留中文列名|第二项" || len(n.Warnings) != 1 || !strings.Contains(n.Warnings[0], "第 1 项") || !strings.Contains(n.Warnings[0], "续行") {
		t.Fatalf("lazy continuation %q %q", n.Deliverables, n.Warnings)
	}
	var b strings.Builder
	b.WriteString("交付物：\n")
	for i := 0; i < 23; i++ {
		b.WriteString("- 一项\n")
	}
	n = ParseNote(b.String())
	if len(n.Deliverables) != 20 || len(n.Warnings) != 1 || !strings.Contains(n.Warnings[0], "超过 20 项") {
		t.Fatalf("many %d %q", len(n.Deliverables), n.Warnings)
	}
}
