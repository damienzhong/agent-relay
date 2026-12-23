package team

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// The checks of a report and their evidence (P2.3.1): a report of flow 2
// has a table 「检查项与证据」, one row per check, whose result is one of a
// few words. AgentRelay reads the table as written and never guesses: a
// report without it is shown as it is, a word it does not know counts as
// not verified. What the owner hands in by hand for an unverified check
// (安排补验) is shown next to it, marked 手动提交; the report never changes.

// Results of a check.
const (
	Measured   = "measured"   // 实测通过
	Simulated  = "simulated"  // 模拟通过
	Failed     = "failed"     // 失败
	Unverified = "unverified" // 未验证
	Running    = "running"    // 执行中 (a report being written)
	Waiting    = "pending"    // 待执行 (a report being written)
	Unknown    = "unknown"    // a word AgentRelay does not know
)

// The sample row of the report format the package shows (evidenceFormat):
// a report that echoes it word for word is not reporting a check, so the
// row is never counted, and a table that holds nothing else is not a table
// of checks. A row that only looks like it (another result, a record of
// its own) is a check like any other.
const (
	sampleItem   = "一项检查"
	sampleResult = "实测通过"
	sampleRecord = "做了什么、看到了什么"
)

var resultWords = map[string]string{"实测通过": Measured, "模拟通过": Simulated, "失败": Failed, "实测失败": Failed, "未验证": Unverified,
	"执行中": Running, "待执行": Waiting}

// ResultNames are the words of each result, as the console and the phone
// show them.
var ResultNames = map[string]string{Measured: "实测通过", Simulated: "模拟通过", Failed: "失败", Unverified: "未验证", Running: "执行中",
	Waiting: "待执行", Unknown: "无法识别"}

// Check is one row of the evidence.
type Check struct {
	Item   string `json:"item"`
	Result string `json:"result"`
	// Raw is the result as written when it is not a known word.
	Raw    string `json:"raw,omitempty"`
	Record string `json:"record"`
	// Manual: handed in by the owner (安排补验); Was is the report's
	// result it replaces, File an attached file in the handoff folder.
	Manual bool   `json:"manual,omitempty"`
	Was    string `json:"was,omitempty"`
	File   string `json:"file,omitempty"`
	At     int64  `json:"at,omitempty"`
	// Same: another row of the report (in any of its tables, listed or
	// not) has the same name. What is handed in by hand is kept by name,
	// so such a row is never supplemented, and no record is laid over it:
	// AgentRelay cannot tell which of the rows it was for.
	Same bool `json:"same,omitempty"`
}

// Evidence is what a task's report says about its checks.
type Evidence struct {
	Checks []Check `json:"checks"`
	// Table: the report has the table. Without it (an older report)
	// nothing is counted and the page shows Text, the report as written.
	Table bool   `json:"table"`
	Text  string `json:"text,omitempty"`
	// Live: read from the report while the turn is still running.
	Live bool `json:"live,omitempty"`
	// Changed: the report file is not the one AgentRelay accepted (its
	// SHA-256 differs, or it cannot be read: Missing). AgentRelay keeps no
	// copy of the accepted file, so what the file says now is shown as
	// the current file only: Verdict is the conclusion recorded when the
	// report was accepted, Note is empty, nothing is laid over the checks
	// and nothing can be supplemented, and the result is never green.
	Changed bool   `json:"changed,omitempty"`
	Missing bool   `json:"missing,omitempty"`
	Verdict string `json:"verdict,omitempty"`
	Note    string `json:"note,omitempty"` // the report's 补充 line
	Path    string `json:"path,omitempty"`
	// Counts: checks done (Tested: 实测通过 and 失败), of them Passed
	// (实测通过) and Failed (失败), all checks, and the checks a
	// supplementary check could still settle (Gaps). Manual are the checks
	// handed in by hand, of them ManualPassed passed and ManualFailed
	// failed. Brief is Summary, the same words on the console and the
	// phone.
	Tested       int      `json:"tested"`
	Passed       int      `json:"passed"`
	Failed       int      `json:"failed"`
	Total        int      `json:"total"`
	Gaps         []string `json:"gaps"`
	Manual       int      `json:"manual"`
	ManualPassed int      `json:"manual_passed"`
	ManualFailed int      `json:"manual_failed"`
	// Open are the gaps 安排补验 can take (each once): none while the
	// report is being written or after it changed, and never a check
	// whose name is not unique (Ambiguous, each once: they stay gaps and
	// the report has to name them apart to be supplemented).
	Open      []string `json:"open"`
	Ambiguous []string `json:"ambiguous"`
	// Unplaced is how many checks handed in by hand are kept but not laid
	// over the report: their check's name is not unique in it, or the
	// report changed after it was accepted.
	Unplaced int `json:"unplaced"`
	// Omitted is how many rows of the report's checks are not listed in
	// Checks (past the first maxChecks, or without a check's name). They
	// are in the counts above with their results (a failure among them is
	// a failure), but they cannot be supplemented here: the evidence is
	// incomplete, and never shown as a clean pass.
	Omitted int    `json:"omitted"`
	Brief   string `json:"summary"`
	// Level is how the result is coloured (LevelOK green, LevelCaution
	// orange, LevelProblem red) for an accepted report, by the same rule
	// as the phone's card (cardLevel).
	Level int `json:"level"`
	// rest are the omitted rows' results, as ParseEvidence counted them.
	rest Omitted
}

// Omitted counts the rows of a report's checks that are not listed: all
// of them (Rows), of them run and passed (Measured) and failed (Failed).
type Omitted struct{ Rows, Measured, Failed int }

const (
	maxChecks = 50
	maxCell   = 300
	maxText   = 64 << 10
)

// ParseEvidence reads the checks of a report: every table after a heading
// naming 检查项 or 证据, and every table whose header has 检查 and 结果,
// in order (a report may split its checks over several tables). The first
// maxChecks rows with a check's name are listed; the rest are counted in
// rest with their results, never dropped. ok is false when there is no
// such table.
func ParseEvidence(text string) (checks []Check, rest Omitted, ok bool) {
	lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
	under := false
	names := map[string]int{} // every named row, listed or not
	defer func() {
		for i := range checks {
			checks[i].Same = names[checks[i].Item] > 1
		}
	}()
	for i := 0; i < len(lines); i++ {
		t := strings.TrimSpace(lines[i])
		if strings.HasPrefix(t, "#") {
			h := strings.TrimSpace(strings.TrimLeft(t, "#"))
			under = strings.Contains(h, "检查项") || strings.Contains(h, "证据")
			continue
		}
		if !strings.HasPrefix(t, "|") {
			continue
		}
		head := cells(t)
		item, result, record := -1, -1, -1
		for j, c := range head {
			switch {
			case result < 0 && strings.Contains(c, "结果"):
				result = j
			case item < 0 && (strings.Contains(c, "检查") || strings.Contains(c, "项目") || strings.Contains(c, "内容")):
				item = j
			case record < 0 && (strings.Contains(c, "记录") || strings.Contains(c, "证据") || strings.Contains(c, "说明")):
				record = j
			}
		}
		if item < 0 || result < 0 || (!under && !strings.Contains(head[item], "检查")) {
			// Not the table of checks: skip the rest of this table.
			for i+1 < len(lines) && strings.HasPrefix(strings.TrimSpace(lines[i+1]), "|") {
				i++
			}
			continue
		}
		rows, sample := 0, false
		for i++; i < len(lines); i++ {
			row := strings.TrimSpace(lines[i])
			if !strings.HasPrefix(row, "|") {
				break
			}
			cs := cells(row)
			if separator(cs) {
				continue
			}
			get := func(j int) string {
				if j < 0 || j >= len(cs) {
					return ""
				}
				return clipRunes(cs[j], maxCell)
			}
			c := Check{Item: get(item), Record: get(record)}
			word := bare(strings.TrimLeft(get(result), "✅⚠️❌⏳🟢🟡🔴 \u200d\ufe0f"))
			if c.Item == sampleItem && word == sampleResult && c.Record == sampleRecord {
				sample = true
				continue
			}
			if r, ok := resultWords[word]; ok {
				c.Result = r
			} else {
				c.Result, c.Raw = Unknown, get(result)
			}
			if c.Item == "" && word == "" && c.Record == "" {
				continue // a blank row
			}
			rows++
			if c.Item != "" {
				names[c.Item]++
			}
			if c.Item == "" || len(checks) >= maxChecks {
				// Counted, not listed: a row without a check's name or past
				// the list's end still says what happened.
				rest.Rows++
				switch c.Result {
				case Measured:
					rest.Measured++
				case Failed:
					rest.Failed++
				}
				continue
			}
			checks = append(checks, c)
		}
		i-- // the loop's own step: the line after the table is read again
		if rows == 0 && sample {
			continue // this table was only the sample
		}
		ok = true
	}
	return checks, rest, ok
}

func cells(row string) []string {
	row = strings.TrimSpace(row)
	row = strings.TrimPrefix(row, "|")
	row = strings.TrimSuffix(row, "|")
	parts := strings.Split(row, "|")
	for i, p := range parts {
		parts[i] = strings.TrimSpace(strings.ReplaceAll(p, "<br>", " "))
	}
	return parts
}

func separator(cs []string) bool {
	for _, c := range cs {
		if strings.Trim(c, ":- ") != "" {
			return false
		}
	}
	return true
}

// gap reports whether a check of a finished report still needs a
// supplementary check: it was not run (simulated, not verified, unknown,
// or left unfinished).
func gap(r string) bool { return r != Measured && r != Failed }

// count fills the counts of e from its checks.
func (e *Evidence) count() {
	if e.Checks == nil {
		e.Checks = []Check{} // an empty table is [] to the console, never null
	}
	// The rows not listed count with their own results.
	e.Omitted = e.rest.Rows
	e.Tested, e.Passed, e.Failed = e.rest.Measured+e.rest.Failed, e.rest.Measured, e.rest.Failed
	e.Total, e.Gaps, e.Open, e.Ambiguous = len(e.Checks)+e.rest.Rows, []string{}, []string{}, []string{}
	e.Manual, e.ManualPassed, e.ManualFailed = 0, 0, 0
	seen := map[string]bool{}
	for _, c := range e.Checks {
		switch {
		case c.Result == Measured:
			e.Tested++
			e.Passed++
		case c.Result == Failed:
			e.Tested++
			e.Failed++
		case !e.Live:
			e.Gaps = append(e.Gaps, c.Item)
			if seen[c.Item] {
				break
			}
			seen[c.Item] = true
			switch {
			case c.Same:
				e.Ambiguous = append(e.Ambiguous, c.Item)
			case e.Table && !e.Changed:
				e.Open = append(e.Open, c.Item)
			}
		}
		if c.Manual {
			e.Manual++
			switch c.Result {
			case Measured:
				e.ManualPassed++
			case Failed:
				e.ManualFailed++
			}
		}
	}
	e.Brief = e.Summary()
}

// evidenceOf reads the evidence of w: the accepted report (its file must
// still be the one accepted), or while the turn runs the report being
// written; the checks handed in by hand are laid over the report's. nil
// when there is no report to read.
func evidenceOf(ctx context.Context, q querier, w *Work, handoff string) (*Evidence, error) {
	if handoff == "" || w.Step == nil || w.Step.Attempt == nil {
		return nil, nil
	}
	// A need's evidence is its developer's self-test (the design steps
	// have none).
	step := int64(0)
	if w.SourceKind == "need" {
		if w.Step.Kind != StepDevelop && !checkKind(w.Step.Kind) && w.Step.Kind != StepFix {
			return nil, nil
		}
		step = w.Step.ID
	}
	var e Evidence
	var path, sum string
	err := q.QueryRowContext(ctx, `SELECT path,sha256 FROM team_artifact WHERE task_id=? AND kind='report' AND late=0 AND (?=0 OR step_id=?) ORDER BY id DESC LIMIT 1`, w.ID, step, step).Scan(&path, &sum)
	switch {
	case err == sql.ErrNoRows:
		if w.State != "running" {
			return nil, nil
		}
		path, e.Live = reportOf(w), true
	case err != nil:
		return nil, err
	}
	rel, b, got, rerr := ReadFile(handoff, path)
	if rerr != nil {
		if e.Live {
			return nil, nil // nothing written yet
		}
		e.Changed, e.Missing, e.Path = true, true, path
		e.Verdict = verdictOf(w, nil) // as accepted
		if e.Unplaced, err = manualCount(ctx, q, w.ID); err != nil {
			return nil, err
		}
		e.count()
		e.Level = cardLevel(e.Verdict, &e)
		return &e, nil
	}
	e.Path = filepath.Join(handoff, rel)
	if !e.Live && got != sum {
		e.Changed = true
	}
	text := string(b)
	e.Checks, e.rest, e.Table = ParseEvidence(text)
	e.Text = text // 查看报告; the whole of it when there is no table
	if len(e.Text) > maxText {
		e.Text = strings.ToValidUTF8(e.Text[:maxText], "") + "\n…（后面还有，打开报告文件看全文）"
	}
	if e.Changed {
		// Not the accepted file: its conclusion and note are not the
		// acceptance's, and the checks handed in by hand were for the
		// accepted one. They are kept and count again once the file is
		// back as accepted.
		e.Verdict = verdictOf(w, nil)
		if e.Unplaced, err = manualCount(ctx, q, w.ID); err != nil {
			return nil, err
		}
		e.count()
		e.Level = cardLevel(e.Verdict, &e)
		return &e, nil
	}
	if !e.Live {
		c := checkReport(w, text)
		e.Verdict = c.verdict
	}
	for _, line := range strings.Split(text, "\n") {
		if m := fieldRE.FindStringSubmatch(line); m != nil && bare(m[1]) == "补充" {
			e.Note = clipRunes(bare(m[2]), 200)
			break
		}
	}
	if !e.Live && e.Table {
		if e.Unplaced, err = manualChecks(ctx, q, w.ID, step, e.Checks); err != nil {
			return nil, err
		}
	}
	e.count()
	if !e.Live {
		e.Level = cardLevel(verdictOf(w, &e), &e)
	}
	return &e, nil
}

// manualChecks lays the checks handed in by hand over checks: the latest
// for an item replaces the report row of that name that still needed
// checking. A record is kept by the check's name only, so it is laid over
// a row only when no other row of the report has that name (Same);
// unplaced counts the records laid over no row.
//
// For a need, only the records handed in for this step's version count
// (step): a supplement of one version is never laid over another one.
func manualChecks(ctx context.Context, q querier, task, step int64, checks []Check) (unplaced int, err error) {
	rows, err := q.QueryContext(ctx, `SELECT item,result,record,file,at FROM team_evidence WHERE task_id=?
 AND (?=0 OR attempt_id IN (SELECT id FROM team_attempt WHERE step_id=?)) ORDER BY id`, task, step, step)
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	for rows.Next() {
		var item, result, record, file string
		var at int64
		if err := rows.Scan(&item, &result, &record, &file, &at); err != nil {
			return 0, err
		}
		placed := false
		for i := range checks {
			c := &checks[i]
			if c.Item != item || c.Same || !(c.Manual || gap(c.Result)) {
				continue
			}
			if !c.Manual {
				c.Was = c.Result
			}
			c.Result, c.Record, c.File, c.At, c.Manual, c.Raw = result, record, file, at, true, ""
			placed = true
		}
		if !placed {
			unplaced++
		}
	}
	return unplaced, rows.Err()
}

// manualCount is how many checks were handed in by hand for task.
func manualCount(ctx context.Context, q querier, task int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_evidence WHERE task_id=?", task).Scan(&n)
	return n, err
}

// ManualCheck is one check the owner handed in by hand.
type ManualCheck struct {
	Item   string `json:"item"`
	Result string `json:"result"` // measured or failed
	Record string `json:"record"`
	File   string `json:"file"`   // an evidence file saved with SaveUpload
	SHA    string `json:"sha256"` // its SHA-256
}

// addEvidence records checks handed in by hand for w's accepted report, in
// tx; it returns the event text.
func addEvidence(ctx context.Context, tx *sql.Tx, env Env, w *Work, checks []ManualCheck, now int64) (string, error) {
	if w.State != "pending" {
		return "", stateErr(w.State)
	}
	e, err := evidenceOf(ctx, tx, w, env.Handoff)
	if err != nil {
		return "", err
	}
	if e == nil || !e.Table || e.Changed {
		return "", Invalid("这份报告没有可以补验的检查项（没有「检查项与证据」，或报告文件改过了）。")
	}
	if len(checks) == 0 || len(checks) > len(e.Checks) {
		return "", Invalid("请至少填一项补验结果。")
	}
	// The gaps and the checks handed in before, each by a name no other
	// row of the report has: a record is kept by name, so a name used
	// twice cannot be told apart and is refused, not guessed.
	open, same := map[string]bool{}, map[string]bool{}
	for _, c := range e.Checks {
		switch {
		case c.Same:
			same[c.Item] = true
		case gap(c.Result) || c.Manual:
			open[c.Item] = true
		}
	}
	var names []string
	for _, c := range checks {
		c.Record = strings.TrimSpace(c.Record)
		if same[c.Item] {
			return "", Invalid("「" + clipRunes(c.Item, 40) + "」在报告里不止一行，AgentRelay 分不清补验的是哪一行，不能按名称补验。请让验收成员把这几行的检查内容改成不同的名字后重新送验。")
		}
		if !open[c.Item] {
			return "", Invalid("「" + clipRunes(c.Item, 40) + "」不是这份报告里还要补验的检查项，请刷新后再试。")
		}
		if c.Result != Measured && c.Result != Failed {
			return "", Invalid("请为「" + clipRunes(c.Item, 40) + "」选「实测通过」或「失败」。")
		}
		if c.Record == "" || utf8.RuneCountInString(c.Record) > 500 || !printable(strings.ReplaceAll(c.Record, "\n", " ")) {
			return "", Invalid("请写明怎么核对的、看到了什么，最多 500 个字。")
		}
		if c.File != "" {
			rel, err := local(env.Handoff, c.File)
			if err != nil || filepath.Dir(rel) != evidenceDir(w) {
				return "", Invalid("附件不是这个任务的补验文件，请重新添加。")
			}
			sum, size, err := fileSum(env.Handoff, rel)
			if err != nil || sum != c.SHA {
				return "", Invalid("附件 " + filepath.Base(rel) + " 读不到或改过了，请重新添加。")
			}
			if err := artifact(ctx, tx, w.ID, w.Step.ID, w.Step.Attempt.ID, "evidence", rel, sum, size, "manual", false, now); err != nil {
				return "", err
			}
			c.File = rel
		}
		if _, err := tx.ExecContext(ctx, "INSERT INTO team_evidence(task_id,attempt_id,item,result,record,file,sha256,at) VALUES(?,?,?,?,?,?,?,?)",
			w.ID, w.Step.Attempt.ID, c.Item, c.Result, c.Record, c.File, c.SHA, now); err != nil {
			return "", err
		}
		names = append(names, "「"+clipRunes(c.Item, 40)+"」"+ResultNames[c.Result])
	}
	return "你手动补交了证据：" + strings.Join(names, "、") + "。标为手动提交，不是 AI 执行的结果；原报告和其他检查项的结果都保留。补验只记入证据，不代表批准上线。", nil
}

// Summary is a short account of evidence for the phone and the console,
// failures first: "1 项失败，需处理。完成 2/2 项检查：1 项实测通过，1 项
// 失败（其中 1 项手动提交）。" A check handed in by hand is counted with
// its own result only.
//
// A report changed after it was accepted says so first, and what its file
// says now is named as the current file's, never as the acceptance's.
func (e *Evidence) Summary() string {
	if e == nil {
		return "报告里没有逐项证据，请打开报告看原文。"
	}
	kept := ""
	if e.Unplaced > 0 {
		kept = fmt.Sprintf("你手动提交的 %d 条补验记录都保留着，报告文件恢复成收下时的样子后重新计入。", e.Unplaced)
	}
	switch {
	case e.Missing:
		return "报告文件在收下后被删掉或读不到了，AgentRelay 没有留原件副本，请找回收下时的报告核对。" + kept
	case e.Changed:
		return "报告文件在收下后被改过，现在文件里写的不能当作验收结果，AgentRelay 没有留原件副本，请核对。现在的文件里：" + e.counts() + kept
	}
	s := e.counts()
	if len(e.Ambiguous) > 0 {
		s += "「" + strings.Join(e.Ambiguous, "」「") + "」在报告里不止一行，分不清是哪一行，不能按名称补验；要补验，请让验收成员改成不同的名字后重新送验。"
	}
	if e.Unplaced > 0 {
		s += fmt.Sprintf("另有 %d 条手动补验记录对应的检查项在报告里不止一行，分不清是哪一行，没有计入（记录都保留着）。", e.Unplaced)
	}
	return s
}

// counts is the account of e's checks for Summary.
func (e *Evidence) counts() string {
	if !e.Table {
		return "报告里没有逐项证据，请打开报告看原文。"
	}
	if e.Total == 0 {
		return "报告的检查项是空的，没有可核对的证据。"
	}
	byHand := func(n int) string {
		if n == 0 {
			return ""
		}
		return fmt.Sprintf("（其中 %d 项手动提交）", n)
	}
	var b strings.Builder
	if e.Failed > 0 && !e.Live {
		fmt.Fprintf(&b, "%d 项失败，需处理。", e.Failed)
	}
	fmt.Fprintf(&b, "完成 %d/%d 项检查", e.Tested, e.Total)
	var parts []string
	if e.Passed > 0 {
		parts = append(parts, fmt.Sprintf("%d 项实测通过", e.Passed)+byHand(e.ManualPassed))
	}
	if e.Failed > 0 {
		parts = append(parts, fmt.Sprintf("%d 项失败", e.Failed)+byHand(e.ManualFailed))
	}
	if len(parts) > 0 {
		b.WriteString("：" + strings.Join(parts, "，"))
	}
	if n := len(e.Gaps); n > 0 {
		fmt.Fprintf(&b, "，还有 %d 项需要补验", n)
	}
	b.WriteString("。")
	if e.Omitted > 0 {
		fmt.Fprintf(&b, "证据不完整：报告里另有 %d 项没有逐项列出（超过 %d 项，或没写检查内容），已计入上面的数字，请打开报告原文核对。", e.Omitted, maxChecks)
	}
	return b.String()
}
