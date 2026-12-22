package team

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// evidenceTable is a table of checks: rows "| 检查 n | result | 记录 n |"
// for n = 1…len(results).
func evidenceTable(results ...string) string {
	var b strings.Builder
	b.WriteString("## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n")
	for i, r := range results {
		fmt.Fprintf(&b, "| 检查 %d | %s | 记录 %d |\n", i+1, r, i+1)
	}
	return b.String()
}

// repeat is n times r.
func repeat(r string, n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = r
	}
	return out
}

// parsed is the evidence of a finished report text, counted.
func parsed(t *testing.T, text string) *Evidence {
	t.Helper()
	var e Evidence
	e.Checks, e.rest, e.Table = ParseEvidence(text)
	e.count()
	return &e
}

// Rows past the list's end are counted with their results, never dropped:
// a failure in row 51 is a failure, and a report whose rows are not all
// listed is never a clean pass (P2.3.1 复核 1).
func TestEvidenceRowsPastTheList(t *testing.T) {
	for _, c := range []struct {
		name                                 string
		results                              []string
		total, tested, failed, gaps, omitted int
		level                                int
		summaryHas                           []string
	}{
		{"49 passed", repeat("实测通过", 49), 49, 49, 0, 0, 0, LevelOK, []string{"完成 49/49 项检查"}},
		{"50 passed", repeat("实测通过", 50), 50, 50, 0, 0, 0, LevelOK, []string{"完成 50/50 项检查"}},
		{"51 passed", repeat("实测通过", 51), 51, 51, 0, 0, 1, LevelCaution, []string{"完成 51/51 项检查", "证据不完整", "另有 1 项没有逐项列出"}},
		{"50th failed", append(repeat("实测通过", 49), "失败"), 50, 50, 1, 0, 0, LevelProblem, []string{"1 项失败，需处理。完成 50/50 项检查"}},
		{"51st failed", append(repeat("实测通过", 50), "失败"), 51, 51, 1, 0, 1, LevelProblem, []string{"1 项失败，需处理。完成 51/51 项检查", "证据不完整"}},
		{"51st not verified", append(repeat("实测通过", 50), "未验证"), 51, 50, 0, 0, 1, LevelCaution, []string{"完成 50/51 项检查", "证据不完整"}},
		{"60th simulated", append(repeat("实测通过", 59), "模拟通过"), 60, 59, 0, 0, 10, LevelCaution, []string{"完成 59/60 项检查", "另有 10 项"}},
		{"49th not verified", append(repeat("实测通过", 48), "未验证"), 49, 48, 0, 1, 0, LevelCaution, []string{"还有 1 项需要补验"}},
	} {
		e := parsed(t, evidenceTable(c.results...))
		if !e.Table || e.Total != c.total || e.Tested != c.tested || e.Failed != c.failed || len(e.Gaps) != c.gaps || e.Omitted != c.omitted ||
			len(e.Checks) != c.total-c.omitted || len(e.Checks) > maxChecks {
			t.Errorf("%s: counts total=%d tested=%d failed=%d gaps=%d omitted=%d listed=%d", c.name, e.Total, e.Tested, e.Failed, len(e.Gaps), e.Omitted, len(e.Checks))
		}
		if got := cardLevel("通过", e); got != c.level {
			t.Errorf("%s: level %d, want %d", c.name, got, c.level)
		}
		for _, s := range c.summaryHas {
			if !strings.Contains(e.Brief, s) {
				t.Errorf("%s: summary %q lacks %q", c.name, e.Brief, s)
			}
		}
	}
}

// A report may split its checks over several tables: every table of
// checks counts (a failure in the second is not lost), a table that is
// not one of checks does not, and a heading right after a table is read.
func TestEvidenceSeveralTables(t *testing.T) {
	head := "| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	for _, c := range []struct {
		name   string
		text   string
		items  []string
		failed int
		level  int
	}{
		{"two tables, the second failed", "## 检查项与证据\n\n" + head + "| 中文列名 | 实测通过 | 一致 |\n\n" + head + "| 空数据 | 失败 | 抛异常 |\n",
			[]string{"中文列名", "空数据"}, 1, LevelProblem},
		{"a heading right after the first table", "## 检查项与证据\n\n" + head + "| 中文列名 | 实测通过 | 一致 |\n## 证据（续）\n\n| 项目 | 结果 | 证据 |\n|---|---|---|\n| 空数据 | 失败 | 抛异常 |\n",
			[]string{"中文列名", "空数据"}, 1, LevelProblem},
		{"another table between", "## 检查项与证据\n\n" + head + "| 中文列名 | 实测通过 | 一致 |\n\n## 文件\n\n| 文件 | 结果 |\n|---|---|\n| a.csv | 已导出 |\n\n## 补充检查\n\n" + head + "| Excel | 未验证 | 缺 Excel |\n",
			[]string{"中文列名", "Excel"}, 0, LevelCaution},
		{"both passed", "## 检查项与证据\n\n" + head + "| 中文列名 | 实测通过 | 一致 |\n\n" + head + "| 空数据 | 实测通过 | 表头 1 行 |\n",
			[]string{"中文列名", "空数据"}, 0, LevelOK},
	} {
		e := parsed(t, c.text)
		var items []string
		for _, ch := range e.Checks {
			items = append(items, ch.Item)
		}
		if strings.Join(items, "|") != strings.Join(c.items, "|") || e.Failed != c.failed || e.Total != len(c.items) {
			t.Errorf("%s: %v failed=%d total=%d", c.name, items, e.Failed, e.Total)
		}
		if got := cardLevel("通过", e); got != c.level {
			t.Errorf("%s: level %d, want %d", c.name, got, c.level)
		}
	}
}

// Only the package's sample row word for word is skipped; a row that
// only looks like it is a check with its own result, and a row without a
// check's name still counts (P2.3.1 复核 1).
func TestEvidenceSampleLookalikes(t *testing.T) {
	head := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	pass := "| 中文列名 | 实测通过 | 一致 |\n"
	for _, c := range []struct {
		name                   string
		text                   string
		total, failed, omitted int
		gaps                   int
		level                  int
	}{
		{"the sample word for word", head + "| 一项检查 | 实测通过 | 做了什么、看到了什么 |\n" + pass, 1, 0, 0, 0, LevelOK},
		{"the sample's name with a failure of its own", head + pass + "| 一项检查 | 失败 | 做了什么、看到了什么：导出失败 |\n", 2, 1, 0, 0, LevelProblem},
		{"the sample's name and record, failed", head + pass + "| 一项检查 | 失败 | 做了什么、看到了什么 |\n", 2, 1, 0, 0, LevelProblem},
		{"the sample's name and record, not verified", head + pass + "| 一项检查 | 未验证 | 做了什么、看到了什么 |\n", 2, 0, 0, 1, LevelCaution},
		{"the sample with a record of its own", head + pass + "| 一项检查 | 实测通过 | 打开了导出的文件 |\n", 2, 0, 0, 0, LevelOK},
		{"a failed row without a name", head + pass + "|  | 失败 | 导出报错 |\n", 2, 1, 1, 0, LevelProblem},
		{"a blank row", head + pass + "|  |  |  |\n", 1, 0, 0, 0, LevelOK},
	} {
		e := parsed(t, c.text)
		if e.Total != c.total || e.Failed != c.failed || e.Omitted != c.omitted || len(e.Gaps) != c.gaps {
			t.Errorf("%s: total=%d failed=%d omitted=%d gaps=%v", c.name, e.Total, e.Failed, e.Omitted, e.Gaps)
		}
		if got := cardLevel("通过", e); got != c.level {
			t.Errorf("%s: level %d, want %d", c.name, got, c.level)
		}
	}
}

// The whole way for a report with 51 checks, the last failed: the detail,
// the list and the phone card all count the failure and none is green; the
// report file is kept as written.
func TestEvidenceRow51EndToEnd(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	id, _, err := f.pick("检查导出")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "waiting")
	report := header(w, "通过") + evidenceTable(append(repeat("实测通过", 50), "失败")...)
	if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(report)); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
		t.Fatal(err)
	}
	e := f.state(id, "pending").Evidence
	if e.Total != 51 || e.Failed != 1 || e.Omitted != 1 || len(e.Checks) != 50 || e.Level != LevelProblem || !strings.Contains(e.Text, "| 检查 51 | 失败 | 记录 51 |") {
		t.Fatalf("detail %+v", e)
	}
	list, err := ListWork(f.ctx, f.db, f.team.ID, f.env.Handoff)
	if err != nil || len(list) != 1 {
		t.Fatal(err, len(list))
	}
	le := list[0].Evidence
	if le == nil || le.Failed != 1 || le.Total != 51 || le.Omitted != 1 || le.Level != LevelProblem || le.Text != "" || len(le.Checks) != 0 || le.Brief != e.Brief {
		t.Fatalf("list %+v", le)
	}
	c, err := ResultCard(f.ctx, f.db, f.env, id)
	if err != nil || c.Level != LevelProblem || !strings.Contains(c.Body, "1 项失败，需处理。完成 51/51 项检查") || !strings.Contains(c.Body, "另有 1 项没有逐项列出") {
		t.Fatalf("card %v %+v", err, c)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.Handoff, reportOf(w))); string(b) != report {
		t.Fatal("the report changed")
	}
}

// 复核 3: a report that passed with one gap, the gap handed in by hand as
// failed. The list carries the same evidence as the detail (1 项失败), so
// it never says the report's 通过 alone; without the handoff folder it
// carries none (the console then says 查看验收结果).
func TestListFollowsTheEvidence(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	id, _, err := f.pick("检查导出")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "waiting")
	report := header(w, "通过") + evidenceTable("实测通过", "未验证")
	if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(report)); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "evidence", func(a *Action) {
		a.Checks = []ManualCheck{{Item: "检查 2", Result: Failed, Record: "导出的文件中文乱码，未达到要求"}}
	}); err != nil {
		t.Fatal(err)
	}
	d := f.state(id, "pending")
	if d.Evidence.Failed != 1 || d.Evidence.Level != LevelProblem {
		t.Fatalf("detail %+v", d.Evidence)
	}
	list, err := ListWork(f.ctx, f.db, f.team.ID, f.env.Handoff)
	if err != nil || len(list) != 1 {
		t.Fatal(err, len(list))
	}
	le := list[0].Evidence
	if le == nil || le.Failed != 1 || le.Manual != 1 || le.Level != LevelProblem || len(le.Gaps) != 0 || le.Brief != d.Evidence.Brief || le.Verdict != "通过" {
		t.Fatalf("list %+v", le)
	}
	if list, err := ListWork(f.ctx, f.db, f.team.ID, ""); err != nil || list[0].Evidence != nil {
		t.Fatalf("list without a handoff folder %v %+v", err, list[0].Evidence)
	}
}

// 复核 4: a result card says to tap 安排补验 only where there are buttons;
// its Plain body names what can be done back on the computer, and a card
// without gaps never mentions 补验.
func TestResultCardPlain(t *testing.T) {
	for _, c := range []struct {
		name    string
		results []string
		gaps    bool
	}{
		{"with a gap", []string{"实测通过", "未验证"}, true},
		{"all passed", []string{"实测通过"}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newWorkFx(t)
			f.exporting(t.TempDir())
			id, _, err := f.pick("检查导出")
			if err != nil {
				t.Fatal(err)
			}
			if err := f.act(id, "start"); err != nil {
				t.Fatal(err)
			}
			w := f.state(id, "waiting")
			if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(header(w, "通过")+evidenceTable(c.results...))); err != nil {
				t.Fatal(err)
			}
			if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
				t.Fatal(err)
			}
			card, err := ResultCard(f.ctx, f.db, f.env, id)
			if err != nil || card.Gaps != c.gaps {
				t.Fatalf("%v %+v", err, card)
			}
			if strings.Contains(card.Plain, "点「安排补验」只补") || !strings.Contains(card.Plain, "回到电脑") {
				t.Fatalf("plain %q", card.Plain)
			}
			if c.gaps {
				if !strings.Contains(card.Body, "点「安排补验」只补缺的这几项") || !strings.Contains(card.Plain, "查看证据、点「安排补验」") {
					t.Fatalf("gaps %q / %q", card.Body, card.Plain)
				}
			} else if strings.Contains(card.Body, "补验") || card.Plain != card.Body {
				t.Fatalf("no gaps %q / %q", card.Body, card.Plain)
			}
			body, plain := card.Body, card.Plain
			card.Add("**到哪里找**：x")
			if card.Body != body+"\n**到哪里找**：x" || card.Plain != plain+"\n**到哪里找**：x" {
				t.Fatalf("add %+v", card)
			}
		})
	}
}
