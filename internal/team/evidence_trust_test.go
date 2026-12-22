package team

import (
	"os"
	"strings"
	"testing"
)

// accept makes a commit task whose reviewer's report is report(w), read
// from the task folder and accepted (pending).
func (f *workFx) accept(t *testing.T, report func(w *Work) string) (int64, string) {
	t.Helper()
	f.exporting(t.TempDir())
	id, _, err := f.pick("检查导出")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "waiting")
	text := report(w)
	if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(text)); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
		t.Fatal(err)
	}
	f.state(id, "pending")
	return id, text
}

// listed is the list's evidence of task id.
func (f *workFx) listed(t *testing.T, id int64) *Evidence {
	t.Helper()
	ws, err := ListWork(f.ctx, f.db, f.team.ID, f.env.Handoff)
	if err != nil {
		t.Fatal(err)
	}
	for _, w := range ws {
		if w.ID == id {
			return w.Evidence
		}
	}
	t.Fatalf("task %d not listed", id)
	return nil
}

// sameTables is a report whose two tables both have an unverified check
// named 导出, with records of their own.
func sameTables(verdict string) func(w *Work) string {
	head := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	return func(w *Work) string {
		return header(w, verdict) + head + "| 中文列名 | 实测通过 | 一致 |\n| 导出 | 未验证 | 中文列名 |\n\n" + head + "| 导出 | 未验证 | 空数据 |\n"
	}
}

// 复核 F1: a record handed in by hand is kept by the check's name, so a
// name used by more than one row (in one table or across tables) is never
// supplemented or laid over: the rows stay gaps, the result is not green,
// and the page says to name them apart. Checking one row never passes the
// other.
func TestSameNameIsNotSupplemented(t *testing.T) {
	head := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	for _, c := range []struct {
		name   string
		report func(w *Work) string
	}{
		{"two tables", sameTables("通过")},
		{"one table", func(w *Work) string {
			return header(w, "通过") + head + "| 中文列名 | 实测通过 | 一致 |\n| 导出 | 未验证 | 中文列名 |\n| 导出 | 未验证 | 空数据 |\n"
		}},
		{"one of them passed", func(w *Work) string {
			return header(w, "通过") + head + "| 中文列名 | 实测通过 | 一致 |\n| 导出 | 实测通过 | 中文列名 |\n| 导出 | 未验证 | 空数据 |\n"
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newWorkFx(t)
			id, _ := f.accept(t, c.report)
			e := f.get(id).Evidence
			if len(e.Ambiguous) != 1 || e.Ambiguous[0] != "导出" || len(e.Open) != 0 || e.Level != LevelCaution || !strings.Contains(e.Brief, "「导出」在报告里不止一行") {
				t.Fatalf("evidence %+v", e)
			}
			err := f.act(id, "evidence", func(a *Action) {
				a.Checks = []ManualCheck{{Item: "导出", Result: Measured, Record: "只验了中文列名，没有检查空数据"}}
			})
			if err == nil || !strings.Contains(err.Error(), "不止一行") || !strings.Contains(err.Error(), "不同的名字") {
				t.Fatalf("supplemented a name used twice: %v", err)
			}
			var n int
			f.db.QueryRow("SELECT COUNT(*) FROM team_evidence WHERE task_id=?", id).Scan(&n)
			if n != 0 {
				t.Fatalf("%d records kept", n)
			}
			e = f.get(id).Evidence
			if e.Manual != 0 || e.Level == LevelOK || len(e.Gaps) == 0 {
				t.Fatalf("after %+v", e)
			}
			if card, err := ResultCard(f.ctx, f.db, f.env, id); err != nil || card.Level == LevelOK || card.Gaps || strings.Contains(card.Body, "点「安排补验」") ||
				!strings.Contains(card.Body, "导出（未验证：空数据）（报告里不止一行，不能按名称补验）") {
				t.Fatalf("card %v %+v", err, card)
			}
			if _, text, more, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneSupplement, "lark:same-1"); more || !strings.Contains(text, "不止一行") {
				t.Fatalf("phone supplement %v %q", more, text)
			}
			if le := f.listed(t, id); le.Level == LevelOK || len(le.Ambiguous) != 1 || len(le.Open) != 0 {
				t.Fatalf("list %+v", le)
			}
		})
	}
}

// A record handed in by an older version for a name the report uses twice
// is kept, never guessed onto the rows: they stay gaps and the record is
// counted as unplaced.
func TestSameNameOldRecord(t *testing.T) {
	f := newWorkFx(t)
	id, _ := f.accept(t, sameTables("通过"))
	w := f.get(id)
	if _, err := f.db.Exec("INSERT INTO team_evidence(task_id,attempt_id,item,result,record,file,sha256,at) VALUES(?,?,?,?,?,?,?,?)",
		id, w.Step.Attempt.ID, "导出", Measured, "只验了中文列名，没有检查空数据", "", "", 1); err != nil {
		t.Fatal(err)
	}
	e := f.get(id).Evidence
	if e.Manual != 0 || e.ManualPassed != 0 || e.Unplaced != 1 || len(e.Gaps) != 2 || e.Level == LevelOK || !strings.Contains(e.Brief, "另有 1 条手动补验记录") {
		t.Fatalf("evidence %+v", e)
	}
	for _, c := range e.Checks {
		if c.Manual {
			t.Fatalf("laid over %+v", c)
		}
	}
	if card, _ := ResultCard(f.ctx, f.db, f.env, id); card.Level == LevelOK {
		t.Fatalf("card %+v", card)
	}
}

// Names that differ are supplemented as before, one at a time: the one
// handed in passes, the other stays a gap.
func TestDistinctNamesPartialSupplement(t *testing.T) {
	f := newWorkFx(t)
	head := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	id, _ := f.accept(t, func(w *Work) string {
		return header(w, "通过") + head + "| 中文列名 | 实测通过 | 一致 |\n| 导出中文列名 | 未验证 | 缺环境 |\n\n" + head + "| 导出空数据 | 未验证 | 缺环境 |\n"
	})
	e := f.get(id).Evidence
	if strings.Join(e.Open, "|") != "导出中文列名|导出空数据" || len(e.Ambiguous) != 0 {
		t.Fatalf("open %+v", e)
	}
	if err := f.act(id, "evidence", func(a *Action) {
		a.Checks = []ManualCheck{{Item: "导出中文列名", Result: Measured, Record: "只验了中文列名，没有检查空数据"}}
	}); err != nil {
		t.Fatal(err)
	}
	e = f.get(id).Evidence
	if e.ManualPassed != 1 || len(e.Gaps) != 1 || e.Gaps[0] != "导出空数据" || e.Level != LevelCaution || e.Unplaced != 0 {
		t.Fatalf("after %+v", e)
	}
}

// 复核 F2: a report changed after it was accepted is shown as changed
// everywhere: the conclusion is the one accepted (not the file's), nothing
// is green, nothing can be supplemented, and the phone says what it shows
// is the current file. Deleted, it says so. Put back as accepted, it reads
// as before, checks handed in by hand included. Unchanged, a clean pass is
// green.
func TestChangedReportIsNotTrusted(t *testing.T) {
	head := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	t.Run("unchanged", func(t *testing.T) {
		f := newWorkFx(t)
		id, _ := f.accept(t, func(w *Work) string { return header(w, "通过") + evidenceTable("实测通过") })
		if e := f.get(id).Evidence; e.Changed || e.Level != LevelOK {
			t.Fatalf("%+v", e)
		}
		if card, _ := ResultCard(f.ctx, f.db, f.env, id); card.Level != LevelOK {
			t.Fatalf("card %+v", card)
		}
	})
	t.Run("changed, deleted, restored", func(t *testing.T) {
		f := newWorkFx(t)
		id, report := f.accept(t, func(w *Work) string {
			return header(w, "退回") + "补充：中文列名不对，退回\n\n" + head + "| 中文列名 | 实测通过 | 一致 |\n| Excel | 未验证 | 缺 Excel |\n"
		})
		if err := f.act(id, "evidence", func(a *Action) {
			a.Checks = []ManualCheck{{Item: "Excel", Result: Measured, Record: "Excel 16 打开正常"}}
		}); err != nil {
			t.Fatal(err)
		}
		w := f.get(id)
		if !strings.HasPrefix(w.Report, f.env.Handoff+"/") {
			t.Fatal("fixture only")
		}
		if e := w.Evidence; e.Changed || e.Verdict != "退回" || e.ManualPassed != 1 || e.Level != LevelProblem {
			t.Fatalf("accepted %+v", e)
		}
		// Changed: 退回 → 通过, the gap filled in the file.
		changed := strings.Replace(strings.Replace(report, "结论：退回", "结论：通过", 1), "| Excel | 未验证 | 缺 Excel |", "| Excel | 实测通过 | 看过 |", 1)
		if err := os.WriteFile(w.Report, []byte(changed), 0o600); err != nil {
			t.Fatal(err)
		}
		e := f.get(id).Evidence
		if !e.Changed || e.Missing || e.Verdict != "退回" || e.Note != "" || e.Level == LevelOK || e.Manual != 0 || e.Unplaced != 1 || len(e.Open) != 0 ||
			!strings.HasPrefix(e.Brief, "报告文件在收下后被改过") || !strings.Contains(e.Brief, "现在的文件里：") || !strings.Contains(e.Text, "结论：通过") {
			t.Fatalf("changed %+v", e)
		}
		if le := f.listed(t, id); !le.Changed || le.Verdict != "退回" || le.Level == LevelOK || le.Brief != e.Brief {
			t.Fatalf("list %+v", le)
		}
		card, err := ResultCard(f.ctx, f.db, f.env, id)
		if err != nil || card.Level == LevelOK || card.Gaps || !strings.Contains(card.Body, "**报告文件在收下后被改过，需要核对**") ||
			!strings.Contains(card.Body, "验收结论：退回（收下报告时记录的）") || strings.Contains(card.Body, "验收结论：通过") || strings.Contains(card.Body, "🟩") {
			t.Fatalf("card %v %+v", err, card)
		}
		if _, text, _, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:ch-1"); !strings.Contains(text, "改过") || !strings.Contains(text, "验收结论：退回") ||
			!strings.Contains(text, "现在文件里的检查项（不是验收结果）") {
			t.Fatalf("phone evidence %q", text)
		}
		if _, text, more, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneSupplement, "lark:ch-2"); more || !strings.Contains(text, "不能补验") {
			t.Fatalf("phone supplement %v %q", more, text)
		}
		if err := f.act(id, "evidence", func(a *Action) {
			a.Checks = []ManualCheck{{Item: "Excel", Result: Measured, Record: "再交一次"}}
		}); err == nil {
			t.Fatal("supplemented a changed report")
		}
		// Deleted.
		if err := os.Remove(w.Report); err != nil {
			t.Fatal(err)
		}
		e = f.get(id).Evidence
		if !e.Changed || !e.Missing || e.Verdict != "退回" || e.Level == LevelOK || !strings.Contains(e.Brief, "删掉或读不到") {
			t.Fatalf("deleted %+v", e)
		}
		if card, _ := ResultCard(f.ctx, f.db, f.env, id); card.Level == LevelOK || !strings.Contains(card.Body, "删掉或读不到了，需要核对") {
			t.Fatalf("deleted card %+v", card)
		}
		if _, text, _, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:ch-3"); !strings.Contains(text, "删掉或读不到") || strings.Contains(text, "没有逐项证据") {
			t.Fatalf("deleted phone %q", text)
		}
		// Restored as accepted: as before, the record by hand counted again.
		if err := os.WriteFile(w.Report, []byte(report), 0o600); err != nil {
			t.Fatal(err)
		}
		e = f.get(id).Evidence
		if e.Changed || e.Verdict != "退回" || e.ManualPassed != 1 || e.Unplaced != 0 || e.Note == "" || e.Level != LevelProblem {
			t.Fatalf("restored %+v", e)
		}
	})
	t.Run("changed clean pass", func(t *testing.T) {
		// The reviewer's case: 退回 accepted, the file then says 通过.
		f := newWorkFx(t)
		id, report := f.accept(t, func(w *Work) string { return header(w, "退回") + evidenceTable("实测通过") })
		w := f.get(id)
		if err := os.WriteFile(w.Report, []byte(strings.Replace(report, "退回", "通过", 1)), 0o600); err != nil {
			t.Fatal(err)
		}
		card, err := ResultCard(f.ctx, f.db, f.env, id)
		if e := f.get(id).Evidence; err != nil || card.Level == LevelOK || e.Verdict != "退回" || e.Level == LevelOK {
			t.Fatalf("%v %+v %+v", err, card, e)
		}
	})
}
