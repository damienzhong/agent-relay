package team

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const pickCommit = "a7c41e2c0ffee0000000000000000000000000cc"

// synthTar is a synthetic git archive: two files, a folder, a link that
// stays inside and entries that must never be written.
func synthTar(t *testing.T, outside string) []byte {
	t.Helper()
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	add := func(h *tar.Header, body string) {
		h.Size = int64(len(body))
		if h.Typeflag == 0 {
			h.Typeflag = tar.TypeReg
		}
		if h.Mode == 0 {
			h.Mode = 0o644
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if body != "" {
			if _, err := tw.Write([]byte(body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeXGlobalHeader, PAXRecords: map[string]string{"comment": pickCommit}}); err != nil {
		t.Fatal(err)
	}
	add(&tar.Header{Name: "src/", Typeflag: tar.TypeDir, Mode: 0o755}, "")
	add(&tar.Header{Name: "src/export.go", Mode: 0o644}, "package export // MARK_COMMITTED\n")
	add(&tar.Header{Name: "run.sh", Mode: 0o755}, "#!/bin/sh\necho hi\n")
	add(&tar.Header{Name: "../escape.txt"}, "NO")
	add(&tar.Header{Name: outside + "/abs.txt"}, "NO")
	add(&tar.Header{Name: "inside", Typeflag: tar.TypeSymlink, Linkname: "src/export.go"}, "")
	add(&tar.Header{Name: "away", Typeflag: tar.TypeSymlink, Linkname: "../../.."}, "")
	add(&tar.Header{Name: "etc", Typeflag: tar.TypeSymlink, Linkname: outside}, "")
	add(&tar.Header{Name: "etc/passwd"}, "NO")
	// A link to the copy's own folder, and a link made through it.
	add(&tar.Header{Name: "self", Typeflag: tar.TypeSymlink, Linkname: "src/.."}, "")
	add(&tar.Header{Name: "self/up", Typeflag: tar.TypeSymlink, Linkname: ".."}, "")
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// exporting sets f's Export to a synthetic archive and counts the calls.
func (f *workFx) exporting(outside string) *int {
	n := new(int)
	data := synthTar(f.t, outside)
	f.env.Export = func(_ context.Context, commit string, w io.Writer) error {
		*n++
		if commit != pickCommit {
			return fmt.Errorf("unexpected commit %s", commit)
		}
		_, err := w.Write(data)
		return err
	}
	return n
}

func (f *workFx) pick(goal string, mod ...func(*CommitIntake)) (int64, bool, error) {
	c := CommitIntake{TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, MemberID: f.qa.ID, Commit: pickCommit, Branch: "feature/export",
		Goal: goal, Request: f.request(), Subject: "导出报表时保留中文列名", At: time.Date(2026, 12, 21, 14, 20, 0, 0, time.Local).UnixMilli(), Dirty: 2}
	for _, m := range mod {
		m(&c)
	}
	return CreateCommit(f.ctx, f.db, f.env, c)
}

// 验证已有成果 → 本地提交: no note, no full commit typed, no round. The
// source is generated, the commit exported into the task folder, the
// project's work tree is not touched; the same commit and goal again
// opens the task.
func TestCommitTask(t *testing.T) {
	f := newWorkFx(t)
	outside := filepath.Join(f.env.Places.Home, "outside")
	mkdirs(t, outside)
	calls := f.exporting(outside)
	dirtyFile := filepath.Join(f.env.Places.Project, "uncommitted.txt")
	if err := os.WriteFile(dirtyFile, []byte("WORK_IN_PROGRESS"), 0o600); err != nil {
		t.Fatal(err)
	}
	goal := "检查中文列名、空数据和日期筛选。\n确认在 Excel 中打开后没有乱码。"
	id, existing, err := f.pick(goal)
	if err != nil || existing {
		t.Fatal(err, existing)
	}
	w := f.state(id, "ready")
	if w.SourceKind != "commit" || w.Version != pickCommit || w.VersionCheck != "local" || w.Round != 1 || w.Source != "本地提交 · feature/export" ||
		w.Title != "导出报表时保留中文列名" || w.Goal != goal || w.Mode != "auto" || w.Step.Attempt.Mode != "auto" || w.Flow != FlowAcceptance {
		t.Fatalf("task %+v", w)
	}
	if *calls != 1 || w.Snapshot == "" {
		t.Fatalf("export %d snapshot %q", *calls, w.Snapshot)
	}
	b, err := os.ReadFile(filepath.Join(w.Snapshot, "src", "export.go"))
	if err != nil || !strings.Contains(string(b), "MARK_COMMITTED") {
		t.Fatalf("snapshot %v %s", err, b)
	}
	if fi, err := os.Stat(filepath.Join(w.Snapshot, "run.sh")); err != nil || fi.Mode()&0o100 == 0 {
		t.Fatalf("executable bit %v", err)
	}
	if l, err := os.Readlink(filepath.Join(w.Snapshot, "inside")); err != nil || l != "src/export.go" {
		t.Fatalf("inside link %q %v", l, err)
	}
	if fi, err := os.Lstat(filepath.Join(w.Snapshot, "etc")); err != nil || fi.Mode()&os.ModeSymlink != 0 {
		t.Fatalf("etc is a link out: %v", err)
	}
	for _, bad := range []string{"away", "uncommitted.txt", "up"} {
		if _, err := os.Lstat(filepath.Join(w.Snapshot, bad)); !os.IsNotExist(err) {
			t.Fatalf("%s written: %v", bad, err)
		}
	}
	for _, bad := range []string{filepath.Join(filepath.Dir(w.Snapshot), "escape.txt"), filepath.Join(outside, "abs.txt"), filepath.Join(outside, "passwd")} {
		if _, err := os.Lstat(bad); !os.IsNotExist(err) {
			t.Fatalf("%s written outside the snapshot", bad)
		}
	}
	if b, _ := os.ReadFile(dirtyFile); string(b) != "WORK_IN_PROGRESS" {
		t.Fatal("the work tree changed")
	}
	src, err := os.ReadFile(filepath.Join(f.env.Handoff, sourceOf(w)))
	if err != nil || !strings.Contains(string(src), pickCommit) || !strings.Contains(string(src), "> 确认在 Excel 中打开后没有乱码。") {
		t.Fatalf("source %v\n%s", err, src)
	}
	pkg, _ := os.ReadFile(w.Package)
	for _, want := range []string{"版本副本：" + w.Snapshot, "## 验收目标", "> 检查中文列名", "检查项与证据", "实测通过", "未验证", "本地提交，只核对本地版本", "不要在那里跑命令"} {
		if !strings.Contains(string(pkg), want) {
			t.Fatalf("package misses %q\n%s", want, pkg)
		}
	}
	if !strings.Contains(w.Instruction, "检查项与证据") {
		t.Fatalf("instruction %q", w.Instruction)
	}
	if !strings.Contains(w.Events[0].Text, "另有 2 个文件没有提交") {
		t.Fatalf("created event %q", w.Events[0].Text)
	}
	j, problem, err := Prepare(f.ctx, f.db, f.env, id, 0)
	if err != nil || problem != "" || j.Snapshot != w.Snapshot || !strings.Contains(j.Prompt, "先 cd 到版本副本里") || !strings.Contains(j.Prompt, w.Snapshot) {
		t.Fatalf("job %v %q %+v", err, problem, j)
	}
	// The same commit and goal again opens the task, and nothing is
	// exported again; another goal is the next round.
	if id2, existing, err := f.pick(goal); err != nil || !existing || id2 != id {
		t.Fatalf("again %d %v %v", id2, existing, err)
	}
	if id2, existing, err := f.pick("  "+goal+"  ", func(c *CommitIntake) { c.Dirty = 0 }); err != nil || !existing || id2 != id {
		t.Fatalf("spaces %d %v %v", id2, existing, err)
	}
	id3, existing, err := f.pick("只看空数据导出")
	if err != nil || existing || id3 == id || f.get(id3).Round != 2 {
		t.Fatalf("another goal %d %v %v", id3, existing, err)
	}
	if *calls != 2 {
		t.Fatalf("exported %d times", *calls)
	}
	// Refusals: no goal, a short commit, a goal too long.
	for _, bad := range []func(*CommitIntake){
		func(c *CommitIntake) { c.Goal = " " },
		func(c *CommitIntake) { c.Commit = "a7c41e2" },
		func(c *CommitIntake) { c.Goal = strings.Repeat("长", MaxGoal+1) },
		func(c *CommitIntake) {
			c.Materials = []Material{{Path: "agentrelay/materials/other-request/x.png", SHA: "x", Size: 1}}
		},
	} {
		if _, _, err := f.pick(goal+"?", bad); err == nil {
			t.Fatal("accepted a bad pick")
		}
	}
}

// A copy left unfinished (no done mark) stays as it is; the next export
// takes the next name. Without git the task stays in 待核对 with a reason.
func TestCommitSnapshotUnfinished(t *testing.T) {
	f := newWorkFx(t)
	id, _, err := f.pick("看看")
	if err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "review")
	if !strings.Contains(w.Reason, "git") {
		t.Fatalf("reason %q", w.Reason)
	}
	half := filepath.Join(f.env.Handoff, snapshotNames(w)[0])
	mkdirs(t, half)
	if err := os.WriteFile(filepath.Join(half, "left.txt"), []byte("LEFT"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.exporting(t.TempDir())
	if err := f.act(id, "recheck"); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "ready")
	if w.Snapshot != filepath.Join(f.env.Handoff, snapshotNames(w)[1]) {
		t.Fatalf("snapshot %q", w.Snapshot)
	}
	if b, _ := os.ReadFile(filepath.Join(half, "left.txt")); string(b) != "LEFT" {
		t.Fatal("the unfinished copy was touched")
	}
}

// 在 Kiro IDE 手动开始, and a team that wants the work seen in the IDE:
// the attempt is manual, never dispatched; the instruction is there.
func TestCommitManualAndVisible(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	id, _, err := f.pick("手动", func(c *CommitIntake) { c.Manual = true })
	if err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "ready")
	if w.Mode != "manual" || w.Step.Attempt.Mode != "manual" || w.Instruction == "" {
		t.Fatalf("manual %+v", w)
	}
	ready, _ := Ready(f.ctx, f.db)
	if len(ready) != 0 {
		t.Fatalf("a manual task is ready to dispatch: %v", ready)
	}
	if err := f.act(id, "copy"); err != nil {
		t.Fatal(err)
	}
	f.state(id, "ready")
	// The team wants it seen: an auto pick becomes manual too, and an
	// auto task made before is not started in the background.
	id2, _, err := f.pick("自动")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec("UPDATE ai_team SET ide_visible=1 WHERE id=?", f.team.ID); err != nil {
		t.Fatal(err)
	}
	if _, problem, _ := Prepare(f.ctx, f.db, f.env, id2, 0); !strings.Contains(problem, "IDE") {
		t.Fatalf("problem %q", problem)
	}
	if err := f.act(id2, "retry"); err != nil {
		t.Fatal(err)
	}
	if w := f.state(id2, "ready"); w.Mode != "manual" || w.Step.Attempt.Mode != "manual" {
		t.Fatalf("retry of a visible team %+v", w.Step.Attempt)
	}
	id3, _, err := f.pick("看得到")
	if err != nil {
		t.Fatal(err)
	}
	if w := f.state(id3, "ready"); w.Mode != "manual" || !strings.Contains(w.Events[0].Text, "在 IDE 里手动开始") {
		t.Fatalf("visible team %+v", w)
	}
}

// A draft has no attempt and exports nothing until it is confirmed.
func TestCommitDraft(t *testing.T) {
	f := newWorkFx(t)
	calls := f.exporting(t.TempDir())
	id, _, err := f.pick("草稿", func(c *CommitIntake) { c.Draft = true })
	if err != nil {
		t.Fatal(err)
	}
	if w := f.state(id, "draft"); w.Step.Attempt != nil || *calls != 0 {
		t.Fatalf("draft %+v %d", w.Step.Attempt, *calls)
	}
	if err := f.act(id, "confirm"); err != nil {
		t.Fatal(err)
	}
	if f.state(id, "ready"); *calls != 1 {
		t.Fatalf("exported %d", *calls)
	}
}

const evidenceReport = `
补充：还缺 Excel 实测，建议暂缓上线

## 检查项与证据

| 检查内容 | 结果 | 验证记录 |
|---|---|---|
| 导出文件的中文列名 | 实测通过 | 6 列名称与原始字段一致 |
| 空账本导出 | **实测通过** | 保留表头，数据为 0 行 |
| 按日期筛选 | ✅ 实测通过 | 导出 12 行 |
| Excel 打开后无乱码 | 未验证 | 缺少 Excel 测试环境 |
| 金额合计 | 模拟通过 | 只跑了替身数据 |
| 列宽 | 看起来没问题 | 读了代码 |
`

func TestParseEvidence(t *testing.T) {
	cs, _, ok := ParseEvidence(evidenceReport)
	if !ok || len(cs) != 6 {
		t.Fatalf("%v %+v", ok, cs)
	}
	want := []string{Measured, Measured, Measured, Unverified, Simulated, Unknown}
	for i, c := range cs {
		if c.Result != want[i] {
			t.Errorf("%s: %s, want %s", c.Item, c.Result, want[i])
		}
	}
	if cs[5].Raw != "看起来没问题" || cs[3].Record != "缺少 Excel 测试环境" {
		t.Fatalf("%+v", cs)
	}
	// Another table first, or no heading: only the checks table counts.
	other := "| 文件 | 说明 |\n|---|---|\n| a | b |\n\n| 检查项 | 结果 | 证据 |\n|--|--|--|\n| x | 失败 | 报错 |\n"
	if cs, _, ok := ParseEvidence(other); !ok || len(cs) != 1 || cs[0].Result != Failed || cs[0].Record != "报错" {
		t.Fatalf("other %v %+v", ok, cs)
	}
	for _, none := range []string{"# 报告\n\n- [x] 检查项\n", "| 文件 | 结果 |\n|---|---|\n| a | 实测通过 |\n"} {
		if _, _, ok := ParseEvidence(none); ok {
			t.Fatalf("found a table in %q", none)
		}
	}
}

// The report's checks on the detail, the gaps, 安排补验 by hand (marked,
// the report unchanged), and an older report without the table shown as
// it is.
func TestEvidenceAndSupplement(t *testing.T) {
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
	report := header(w, "需要产品决策") + evidenceReport
	if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(report)); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "pending")
	e := w.Evidence
	if e == nil || !e.Table || e.Tested != 3 || e.Total != 6 || len(e.Gaps) != 3 || e.Verdict != "需要产品决策" || e.Note != "还缺 Excel 实测，建议暂缓上线" || e.Changed {
		t.Fatalf("evidence %+v", e)
	}
	if e.Summary() != "完成 3/6 项检查：3 项实测通过，还有 3 项需要补验。" || e.Brief != e.Summary() || e.Passed != 3 || e.Failed != 0 || e.Manual != 0 {
		t.Fatalf("summary %q %+v", e.Summary(), e)
	}
	// Phone: the card, 安排补验 (one event per tap), the steps.
	c, err := ResultCard(f.ctx, f.db, f.env, id)
	if err != nil || !c.Gaps || !strings.Contains(c.Title, "导出报表时保留中文列名") || !strings.Contains(c.Body, "本地版本 a7c41e2") ||
		!strings.Contains(c.Body, "**还缺 Excel 实测，建议暂缓上线**") || !strings.Contains(c.Body, "🟩🟩🟩🟨🟨🟨") || !strings.Contains(c.Body, "Excel 打开后无乱码（未验证：缺少 Excel 测试环境）") {
		t.Fatalf("card %v %+v", err, c)
	}
	for i := 0; i < 2; i++ {
		_, text, more, err := PhoneAction(f.ctx, f.db, f.env, id, PhoneSupplement, "lark:tap-1")
		if err != nil || !more || !strings.Contains(text, "只补验") || !strings.Contains(text, "不调用 AI") || !strings.Contains(text, "不代表批准上线") {
			t.Fatalf("supplement %v %q", err, text)
		}
	}
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_event WHERE task_id=? AND kind='supplement'", id).Scan(&n)
	if n != 1 {
		t.Fatalf("supplement events %d", n)
	}
	if _, text, _, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneSteps, "lark:tap-2"); !strings.Contains(text, "1. 手动核对「Excel 打开后无乱码」") || strings.Contains(text, f.env.Handoff) || strings.Contains(text, w.Snapshot) {
		t.Fatalf("steps %q", text)
	}
	if _, text, _, _ := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:tap-3"); !strings.Contains(text, "完成 3/6 项检查：3 项实测通过") || !strings.Contains(text, "**无法识别** 列宽") || strings.Contains(text, f.env.Handoff) {
		t.Fatalf("evidence %q", text)
	}
	// By hand in the console: a gap only, with a screenshot.
	shot, sum, err := SaveUpload(f.ctx, f.db, f.env, f.team.ID, id, f.request(), "Excel 截图.png", []byte("PNG"))
	if err != nil || !strings.HasPrefix(shot, evidenceDir(w)) {
		t.Fatalf("upload %q %v", shot, err)
	}
	if _, _, err := SaveUpload(f.ctx, f.db, f.env, f.team.ID, id, f.request(), "run.sh", []byte("x")); err == nil {
		t.Fatal("kept a script")
	}
	for _, bad := range []ManualCheck{
		{Item: "导出文件的中文列名", Result: Measured, Record: "看过"},     // not a gap
		{Item: "Excel 打开后无乱码", Result: Simulated, Record: "看过"}, // not a result by hand
		{Item: "Excel 打开后无乱码", Result: Measured, Record: ""},    // no record
		{Item: "Excel 打开后无乱码", Result: Measured, Record: "看过", File: "../x.png", SHA: sum},
	} {
		if err := f.act(id, "evidence", func(a *Action) { a.Checks = []ManualCheck{bad} }); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	if err := f.act(id, "evidence", func(a *Action) {
		a.Checks = []ManualCheck{{Item: "Excel 打开后无乱码", Result: Measured, Record: "在 Excel 16 打开，中文列名正常", File: shot, SHA: sum}}
	}); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "pending")
	e = w.Evidence
	got := e.Checks[3]
	if !got.Manual || got.Result != Measured || got.Was != Unverified || got.File != shot || e.Tested != 4 || len(e.Gaps) != 2 ||
		e.Passed != 4 || e.Manual != 1 || e.ManualPassed != 1 || e.ManualFailed != 0 {
		t.Fatalf("after supplement %+v %+v", got, e)
	}
	if e.Brief != "完成 4/6 项检查：4 项实测通过（其中 1 项手动提交），还有 2 项需要补验。" {
		t.Fatalf("summary after supplement %q", e.Brief)
	}
	if b, _ := os.ReadFile(filepath.Join(f.env.Handoff, reportOf(w))); string(b) != report {
		t.Fatal("the report changed")
	}
	if last := w.Events[len(w.Events)-1].Text; !strings.Contains(last, "手动提交") || !strings.Contains(last, "不代表批准上线") {
		t.Fatalf("event %q", last)
	}
	// The report file swapped after acceptance is told, not read as passed.
	if err := os.Remove(filepath.Join(f.env.Handoff, reportOf(w))); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(f.env.Handoff, reportOf(w)), []byte(header(w, "通过")), 0o600); err != nil {
		t.Fatal(err)
	}
	if e := f.get(id).Evidence; !e.Changed {
		t.Fatalf("changed report %+v", e)
	}
	// An older report (no table): its text, nothing counted, no 补验.
	id2, _, err := f.create(f.intake(f.note, false))
	if err != nil {
		t.Fatal(err)
	}
	if err := f.act(id2, "start"); err != nil {
		t.Fatal(err)
	}
	w2 := f.get(id2)
	if err := f.act(id2, "report", func(a *Action) { a.Text = header(w2, "通过") }); err != nil {
		t.Fatal(err)
	}
	e2 := f.state(id2, "pending").Evidence
	if e2 == nil || e2.Table || e2.Total != 0 || len(e2.Gaps) != 0 || !strings.Contains(e2.Text, "- [x] 检查项") {
		t.Fatalf("old report %+v", e2)
	}
	if c, _ := ResultCard(f.ctx, f.db, f.env, id2); c.Gaps || !strings.Contains(c.Body, "没有逐项证据") || !strings.Contains(c.Body, "验收结论：通过") {
		t.Fatalf("old card %+v", c)
	}
	if err := f.act(id2, "evidence", func(a *Action) { a.Checks = []ManualCheck{{Item: "检查项", Result: Measured, Record: "x"}} }); err == nil {
		t.Fatal("supplemented a report without checks")
	}
}

// While a turn runs, the report being written is shown as it is (live),
// and nothing counts as a gap yet.
func TestEvidenceLive(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	id, _, _ := f.pick("实时")
	if _, err := f.db.Exec("UPDATE team_task SET state='running' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	w := f.get(id)
	if w.Evidence != nil {
		t.Fatalf("evidence before any report %+v", w.Evidence)
	}
	draft := "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 中文列名 | 实测通过 | 一致 |\n| 日期筛选 | 执行中 | 正在核对 |\n| Excel | 待执行 | 等上一项 |\n"
	if err := os.WriteFile(filepath.Join(f.env.Handoff, reportOf(w)), []byte(draft), 0o600); err != nil {
		t.Fatal(err)
	}
	e := f.get(id).Evidence
	if e == nil || !e.Live || e.Tested != 1 || e.Total != 3 || len(e.Gaps) != 0 || e.Checks[1].Result != Running || e.Checks[2].Result != Waiting {
		t.Fatalf("live %+v", e)
	}
}

// A task of flow 1 keeps its package as it was: no table asked for.
func TestFlowOnePackage(t *testing.T) {
	f := newWorkFx(t)
	id, _, _ := f.create(f.intake(f.note, true))
	if _, err := f.db.Exec("UPDATE team_task SET flow=1 WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "confirm"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "ready")
	pkg, _ := os.ReadFile(w.Package)
	if strings.Contains(string(pkg), "检查项与证据") || strings.Contains(w.Instruction, "检查项与证据") || !strings.Contains(string(pkg), "流程版本：1") {
		t.Fatalf("flow 1 package\n%s", pkg)
	}
	// A note sent before flow 2 is still found when sent again.
	if id2, existing, _ := f.create(f.intake(f.note, false)); !existing || id2 != id {
		t.Fatal("a flow 1 task was not found again")
	}
}

// The counts and the summary keep done, passed, failed and handed in by
// hand apart: a check handed in by hand is counted with its own result
// only, and failures come first (P2.3.1 初验 A).
func TestEvidenceSummaryCounts(t *testing.T) {
	m := func(r string) Check { return Check{Item: r, Result: r} }
	hand := func(r string) Check { return Check{Item: "补" + r, Result: r, Manual: true, Was: Unverified} }
	for _, c := range []struct {
		name                                         string
		e                                            Evidence
		tested, passed, failed, manual, mpass, mfail int
		gaps                                         int
		want                                         string
	}{
		{"all passed", Evidence{Table: true, Checks: []Check{m(Measured), m(Measured)}}, 2, 2, 0, 0, 0, 0, 0,
			"完成 2/2 项检查：2 项实测通过。"},
		{"all failed", Evidence{Table: true, Checks: []Check{m(Failed), m(Failed)}}, 2, 0, 2, 0, 0, 0, 0,
			"2 项失败，需处理。完成 2/2 项检查：2 项失败。"},
		{"mixed, the failure by hand", Evidence{Table: true, Checks: []Check{m(Measured), hand(Failed)}}, 2, 1, 1, 1, 0, 1, 0,
			"1 项失败，需处理。完成 2/2 项检查：1 项实测通过，1 项失败（其中 1 项手动提交）。"},
		{"mixed, a pass by hand", Evidence{Table: true, Checks: []Check{m(Failed), hand(Measured), m(Measured)}}, 3, 2, 1, 1, 1, 0, 0,
			"1 项失败，需处理。完成 3/3 项检查：2 项实测通过（其中 1 项手动提交），1 项失败。"},
		{"both by hand", Evidence{Table: true, Checks: []Check{hand(Measured), hand(Failed), m(Unverified)}}, 2, 1, 1, 2, 1, 1, 1,
			"1 项失败，需处理。完成 2/3 项检查：1 项实测通过（其中 1 项手动提交），1 项失败（其中 1 项手动提交），还有 1 项需要补验。"},
		{"gaps only", Evidence{Table: true, Checks: []Check{m(Simulated), m(Unverified), m(Unknown)}}, 0, 0, 0, 0, 0, 0, 3,
			"完成 0/3 项检查，还有 3 项需要补验。"},
		{"no table", Evidence{Text: "# 报告"}, 0, 0, 0, 0, 0, 0, 0, "报告里没有逐项证据，请打开报告看原文。"},
		{"empty table", Evidence{Table: true}, 0, 0, 0, 0, 0, 0, 0, "报告的检查项是空的，没有可核对的证据。"},
		{"live", Evidence{Table: true, Live: true, Checks: []Check{m(Failed), m(Running)}}, 1, 0, 1, 0, 0, 0, 0,
			"完成 1/2 项检查：1 项失败。"},
	} {
		e := c.e
		e.count()
		if e.Tested != c.tested || e.Passed != c.passed || e.Failed != c.failed || e.Manual != c.manual || e.ManualPassed != c.mpass ||
			e.ManualFailed != c.mfail || len(e.Gaps) != c.gaps {
			t.Errorf("%s: counts %+v", c.name, e)
		}
		if e.Brief != c.want || e.Summary() != c.want {
			t.Errorf("%s: summary %q, want %q", c.name, e.Brief, c.want)
		}
	}
}

// 初验 A: one check measured, the other not verified and then handed in by
// hand as failed. The console's evidence and the phone say 1 项失败，需处理,
// and the pass is not called handed in.
func TestSupplementFailedIsAFailure(t *testing.T) {
	for _, verdict := range []string{"需要产品决策", "退回", "通过"} {
		t.Run(verdict, func(t *testing.T) {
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
			report := header(w, verdict) + "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n" +
				"| 中文列名 | 实测通过 | 6 列一致 |\n| Excel 打开 | 未验证 | 缺少 Excel |\n"
			if _, _, err := Publish(f.env.Handoff, reportOf(w), []byte(report)); err != nil {
				t.Fatal(err)
			}
			if err := f.act(id, "report", func(a *Action) { a.FromFile = true }); err != nil {
				t.Fatal(err)
			}
			if err := f.act(id, "evidence", func(a *Action) {
				a.Checks = []ManualCheck{{Item: "Excel 打开", Result: Failed, Record: "Excel 16 打开后中文列名乱码"}}
			}); err != nil {
				t.Fatal(err)
			}
			e := f.state(id, "pending").Evidence
			if e.Tested != 2 || e.Passed != 1 || e.Failed != 1 || e.Manual != 1 || e.ManualPassed != 0 || e.ManualFailed != 1 || len(e.Gaps) != 0 || e.Verdict != verdict {
				t.Fatalf("evidence %+v", e)
			}
			want := "1 项失败，需处理。完成 2/2 项检查：1 项实测通过，1 项失败（其中 1 项手动提交）。"
			if e.Brief != want {
				t.Fatalf("summary %q", e.Brief)
			}
			c, err := ResultCard(f.ctx, f.db, f.env, id)
			if err != nil || c.Gaps || !strings.Contains(c.Body, want) || !strings.Contains(c.Body, "🟩🟥") ||
				!strings.Contains(c.Body, "**失败**：Excel 打开（失败：Excel 16 打开后中文列名乱码）（手动提交）") || strings.Contains(c.Body, "中文列名（手动提交）") {
				t.Fatalf("card %v %+v", err, c)
			}
			_, text, _, err := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:tap-a")
			if err != nil || !strings.Contains(text, want) || !strings.Contains(text, "**失败** Excel 打开：Excel 16 打开后中文列名乱码（手动提交）") ||
				strings.Contains(text, "6 列一致（手动提交）") {
				t.Fatalf("phone evidence %v %q", err, text)
			}
		})
	}
}

// 初验 B: a team that wants the work seen in the IDE. The draft already
// says manual (no attempt yet), confirming it makes a manual attempt that
// AgentRelay does not start, 我已在 IDE 开始 is the start time the detail
// shows, and pausing, resuming and another attempt stay manual (the new
// attempt not marked started).
func TestVisibleTeamStaysManual(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	if _, err := f.db.Exec("UPDATE ai_team SET ide_visible=1 WHERE id=?", f.team.ID); err != nil {
		t.Fatal(err)
	}
	id, _, err := f.pick("草稿", func(c *CommitIntake) { c.Draft = true })
	if err != nil {
		t.Fatal(err)
	}
	if w := f.state(id, "draft"); w.Mode != "manual" || w.Step.Attempt != nil {
		t.Fatalf("draft %+v %+v", w.Mode, w.Step.Attempt)
	}
	if err := f.act(id, "confirm"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "ready")
	if w.Mode != "manual" || w.Step.Attempt == nil || w.Step.Attempt.Mode != "manual" || w.Step.Attempt.Marked != 0 || w.Instruction == "" {
		t.Fatalf("confirmed %+v %+v", w.Mode, w.Step.Attempt)
	}
	if j, _, err := Prepare(f.ctx, f.db, f.env, id, 0); j != nil || err != nil {
		t.Fatalf("a manual task was prepared for the background: %+v %v", j, err)
	}
	// Paused and resumed before it started: still waiting in the IDE.
	if err := f.act(id, "pause"); err != nil {
		t.Fatal(err)
	}
	f.state(id, "paused")
	if err := f.act(id, "resume"); err != nil {
		t.Fatal(err)
	}
	if w := f.state(id, "ready"); w.Step.Attempt.Mode != "manual" {
		t.Fatalf("resumed %+v", w.Step.Attempt)
	}
	first := f.get(id).Step.Attempt.ID
	f.env.Now = func() time.Time { return time.Date(2026, 12, 20, 9, 30, 0, 0, time.Local) }
	if err := f.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "waiting")
	marked := time.Date(2026, 12, 20, 9, 30, 0, 0, time.Local).UnixMilli()
	if w.Step.Attempt.ID != first || w.Step.Attempt.Marked != marked || w.Run != nil {
		t.Fatalf("started %+v run %+v", w.Step.Attempt, w.Run)
	}
	// Paused while waiting and resumed: the mark stays.
	if err := f.act(id, "pause"); err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "resume"); err != nil {
		t.Fatal(err)
	}
	if w := f.get(id); w.Step.Attempt.ID != first || w.Step.Attempt.Marked != marked {
		t.Fatalf("resumed after start %s %+v", w.State, w.Step.Attempt)
	}
	// Another attempt: manual again, not marked.
	if err := f.act(id, "retry"); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "ready")
	if w.Step.Attempt.ID == first || w.Step.Attempt.Mode != "manual" || w.Step.Attempt.Marked != 0 {
		t.Fatalf("retry %+v", w.Step.Attempt)
	}
	// Directly generated (no draft): manual from the start.
	id2, _, err := f.pick("直接生成")
	if err != nil {
		t.Fatal(err)
	}
	if w := f.state(id2, "ready"); w.Mode != "manual" || w.Step.Attempt.Mode != "manual" || w.Step.Attempt.Marked != 0 {
		t.Fatalf("direct %+v %+v", w.Mode, w.Step.Attempt)
	}
}

// 复验 R1: a report whose 「检查项与证据」 has the header and no rows. It is
// accepted as written; the console gets [] for the checks and the gaps
// (never null), and the phone says there is nothing to check.
func TestEmptyEvidenceTable(t *testing.T) {
	f := newWorkFx(t)
	f.exporting(t.TempDir())
	id, _, err := f.pick("空表")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.act(id, "start"); err != nil {
		t.Fatal(err)
	}
	w := f.state(id, "waiting")
	report := header(w, "通过") + "## 检查项与证据\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"
	if err := f.act(id, "report", func(a *Action) { a.Text = report }); err != nil {
		t.Fatal(err)
	}
	w = f.state(id, "pending")
	b, err := json.Marshal(w.Evidence)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"checks":[]`) || !strings.Contains(string(b), `"gaps":[]`) || !strings.Contains(string(b), `"table":true`) || !strings.Contains(string(b), `"total":0`) {
		t.Fatalf("evidence json %s", b)
	}
	c, err := ResultCard(f.ctx, f.db, f.env, id)
	if err != nil || c.Gaps || !strings.Contains(c.Body, "报告的检查项是空的，没有可核对的证据。") || !strings.Contains(c.Body, "不能算验收通过") {
		t.Fatalf("card %v %+v", err, c)
	}
	if _, text, _, err := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:tap-e"); err != nil || !strings.Contains(text, "验收结论：通过") || !strings.Contains(text, "没有可核对的证据") {
		t.Fatalf("phone %v %q", err, text)
	}
}

// 复验 R2: handing in the missing check by hand settles the evidence but
// not the conclusion; the phone's 查看证据 still names it.
func TestSupplementKeepsVerdict(t *testing.T) {
	for _, verdict := range []string{"退回", "需要产品决策", "通过"} {
		f := newWorkFx(t)
		f.exporting(t.TempDir())
		id, _, err := f.pick("补验不改结论")
		if err != nil {
			t.Fatal(err)
		}
		if err := f.act(id, "start"); err != nil {
			t.Fatal(err)
		}
		w := f.state(id, "waiting")
		report := header(w, verdict) + "补充：导出范围不符合规则，需研发修复\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n" +
			"| 中文列名 | 实测通过 | 6 列一致 |\n| 空账本 | 未验证 | 没有空账本数据 |\n"
		if err := f.act(id, "report", func(a *Action) { a.Text = report }); err != nil {
			t.Fatal(err)
		}
		if err := f.act(id, "evidence", func(a *Action) {
			a.Checks = []ManualCheck{{Item: "空账本", Result: Measured, Record: "空账本导出保留表头"}}
		}); err != nil {
			t.Fatal(err)
		}
		e := f.state(id, "pending").Evidence
		if e.Verdict != verdict || len(e.Gaps) != 0 || e.Passed != 2 || e.ManualPassed != 1 {
			t.Fatalf("%s: evidence %+v", verdict, e)
		}
		if c, err := ResultCard(f.ctx, f.db, f.env, id); err != nil || !strings.Contains(c.Body, "**导出范围不符合规则，需研发修复**\n验收结论："+verdict+"\n") {
			t.Fatalf("%s: card %v %q", verdict, err, c.Body)
		}
		_, text, _, err := PhoneAction(f.ctx, f.db, f.env, id, PhoneEvidence, "lark:tap-v")
		if err != nil || !strings.Contains(text, "验收结论："+verdict) || !strings.Contains(text, "2 项实测通过（其中 1 项手动提交）") {
			t.Fatalf("%s: phone %v %q", verdict, err, text)
		}
	}
}
