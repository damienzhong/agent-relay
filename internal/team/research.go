package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// 调研整理 (v27 17a, research): a research member reads the code, the
// documents and whatever the owner's words name, and delivers a report
// (结论, a table, the options it did not take). It works in an isolated
// copy like a developer, only reads, and the owner reads the conclusion:
// there is no tester, no assessment and nothing merged into main. 收下
// closes the need and keeps the report in the project's docs/调研/.

// FlowAnswer (管家直接答) is the butler answering by itself in its
// read-only turn: no task, no member.
const FlowAnswer = "answer"

// research: a need of 调研整理.
func research(w *Work) bool { return w.NeedFlow == NeedResearch }

// alone: a need with no tester, where the owner looks at what the one
// member delivered (一个人干, 调研整理).
func alone(w *Work) bool { return solo(w) || research(w) }

// RoleModel is the model and effort picked for one role of a task. Empty
// fields keep the member's own.
type RoleModel struct {
	Model  string `json:"model,omitempty"`
	Effort string `json:"effort,omitempty"`
}

var taskRoles = map[string]bool{"product": true, "dev": true, "qa": true, "research": true}

// modelsJSON checks the models picked for a task and writes them for
// team_task.member_models ("" when none).
func modelsJSON(in map[string]RoleModel) (string, error) {
	out := map[string]RoleModel{}
	for role, m := range in {
		m.Model, m.Effort = strings.TrimSpace(m.Model), strings.TrimSpace(m.Effort)
		if !taskRoles[role] {
			return "", Invalid("请求无效，请刷新页面后重试。")
		}
		if m.Model != "" && !modelIDRE.MatchString(m.Model) || m.Effort != "" && !modelIDRE.MatchString(m.Effort) {
			return "", Invalid("模型 ID 的写法不对，请重新选择。")
		}
		if m.Model != "" || m.Effort != "" {
			out[role] = m
		}
	}
	if len(out) == 0 {
		return "", nil
	}
	b, _ := json.Marshal(out)
	return string(b), nil
}

// taskModel is the model task picked for role (zero when none).
func taskModel(ctx context.Context, q querier, task int64, role string) (RoleModel, error) {
	var raw string
	if err := q.QueryRowContext(ctx, "SELECT member_models FROM team_task WHERE id=?", task).Scan(&raw); err != nil || raw == "" {
		return RoleModel{}, err
	}
	var all map[string]RoleModel
	if json.Unmarshal([]byte(raw), &all) != nil {
		return RoleModel{}, nil
	}
	return all[role], nil
}

// memberCheck is env.Member for m as it runs task: with the model the
// task picked for its role ("" when usable, or with no check).
func memberCheck(ctx context.Context, q querier, env Env, task int64, m Member) string {
	if m.Tool == "custom" {
		// A custom model has no IDE (design 第 3 版): in a team that wants
		// the work seen in the IDE the member cannot take it.
		var visible bool
		if err := q.QueryRowContext(ctx, `SELECT a.ide_visible FROM ai_team a JOIN team_task t ON t.team_id=a.id WHERE t.id=?`, task).Scan(&visible); err == nil && visible {
			return CustomNoIDE(Assistant(m.Tool, m.Model))
		}
	}
	if env.Member == nil {
		return ""
	}
	rm, err := taskModel(ctx, q, task, m.Role)
	if err != nil {
		return err.Error()
	}
	return env.Member(ctx, withModel(m, rm))
}

// withModel is m running with the model picked for its task: a picked
// model replaces the member's and its effort; an effort alone keeps the
// member's model. Kiro takes an effort only with a model.
func withModel(m Member, rm RoleModel) Member {
	switch {
	case rm.Model != "":
		m.Model, m.Effort = rm.Model, rm.Effort
	case rm.Effort != "":
		m.Effort = rm.Effort
	}
	if m.Tool == "kiro" && m.Model == "" {
		m.Effort = ""
	}
	return m
}

// reportBody is a research report without its header lines (任务、步骤 …):
// from its first section on.
func reportBody(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	if i := strings.Index(text, "\n## "); i >= 0 {
		return strings.TrimSpace(text[i+1:]) + "\n"
	}
	return strings.TrimSpace(text) + "\n"
}

// keepReport saves a research report in the project's docs/调研/ as
// <T-x> <title>.md, never over a file that is there (a number is added).
// It returns the path relative to the project.
func keepReport(project string, w *Work, text string) (string, error) {
	if project == "" || !filepath.IsAbs(project) {
		return "", fmt.Errorf("no project")
	}
	dir := filepath.Join(project, "docs", "调研")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	name := Code(w.ID) + " " + strings.Map(func(r rune) rune {
		if strings.ContainsRune(`/\:*?"<>|`, r) || r < 32 {
			return '-'
		}
		return r
	}, clipRunes(oneLine(w.Title), 30))
	for i := 1; i < 100; i++ {
		file := name + ".md"
		if i > 1 {
			file = fmt.Sprintf("%s (%d).md", name, i)
		}
		path := filepath.Join(dir, file)
		f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if os.IsExist(err) {
			continue
		}
		if err != nil {
			return "", err
		}
		_, err = f.WriteString(text)
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(path)
			return "", err
		}
		return filepath.Join("docs", "调研", file), nil
	}
	return "", fmt.Errorf("too many reports named %s", name)
}

// researchDone is the owner taking the report of a research need (收下):
// the decision is recorded on this version, the report is kept in the
// project's docs/调研/ and the need ends. Nothing is tested or merged.
func researchDone(ctx context.Context, db *sql.DB, env Env, w *Work, d Decide, round int, cur *Product) (Decided, error) {
	var project string
	if err := db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", w.TeamID).Scan(&project); err != nil {
		return Decided{}, err
	}
	kept := ""
	rel, err := filepath.Rel(env.Handoff, cur.Path)
	if err == nil {
		var raw []byte
		if rel, raw, _, err = ReadFile(env.Handoff, rel); err == nil {
			kept, err = keepReport(project, w, reportBody(string(raw)))
		}
	}
	text := fmt.Sprintf("你在%s收下了调研报告第 %d 版，需求结束。", channelNames[d.Channel], round)
	if err == nil {
		text += "报告存进了项目的 " + kept + "（没有提交，要不要进 git 由你定）。"
	} else {
		text += "报告没能存进项目的 docs/调研/（" + clip(err.Error(), 80) + "），交接文件夹里的原文还在。"
	}
	text += "只读调研：没有改项目文件，没有测试，也没有合进 main。"
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,screen,answers,at) VALUES(?,?,?,?,?,?,?,?,?,?)",
		w.ID, d.Step, "approve", d.Channel, d.Request, "report:"+rel, kept, "", "", now); err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			t, _, err := productDecided(ctx, db, d.Step, round, round)
			return Decided{Text: t, Latest: round}, err
		}
		return Decided{}, err
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='closed',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='pending'", now, w.ID)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return Decided{}, Conflict
	}
	if err := event(ctx, tx, w.ID, d.Step, 0, "passed", d.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	return Decided{Done: true, Text: text, Latest: round}, nil
}

// EmptyChanges is the digest of a copy with no change (a version that
// changed no file).
var EmptyChanges = func() string { h := sha256.Sum256(nil); return "sha256:" + hex.EncodeToString(h[:]) }()

// readOnly: the need's current step handed in a read-only answer: a
// research report, or a developer's version that changed no file.
func readOnly(w *Work) bool {
	return w.SourceKind == "need" && w.Step != nil && w.Step.Kind == StepDevelop && (research(w) || w.prodDigest == EmptyChanges)
}

// deliveredKind is what w's current step handed in (Work.Delivered).
func deliveredKind(w *Work) string {
	if w.SourceKind != "need" || w.Step == nil || w.Step.State != "reported" {
		return ""
	}
	switch {
	case w.Step.Kind == StepDesign:
		return "design"
	case readOnly(w):
		return "read"
	case w.Step.Kind == StepDevelop:
		return "code"
	}
	return ""
}

// keepReadOnly records the product of a version that changed no file but
// was not recorded at delivery (a copy whose manifest was too big to read
// then). Only an empty change is recorded this way: nothing in it can
// have changed since.
func keepReadOnly(ctx context.Context, db *sql.DB, w *Work) error {
	d := w.Delivery
	if d == nil || d.Digest != EmptyChanges || w.prodDigest != "" || w.State != "pending" || w.Step.State != "reported" || w.Step.Attempt == nil || research(w) ||
		w.Evidence == nil || w.Evidence.Changed || parseDev(w.Evidence.Text).verdict != "已完成" {
		return nil
	}
	rel, err := filepath.Rel(w.Handoff, d.Copy)
	if err != nil {
		return nil
	}
	r, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO team_product(task_id,step_id,n,digest,copy,design,at) SELECT ?,?,?,?,?,?,? WHERE EXISTS(SELECT 1 FROM team_artifact WHERE step_id=? AND kind='report' AND late=0)",
		w.ID, w.Step.ID, w.Step.Round, EmptyChanges, rel, d.Version, time.Now().UnixMilli(), w.Step.ID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 1 {
		w.prodDigest = EmptyChanges
		w.Label, w.Delivered = needStateName(w), deliveredKind(w)
		// The reason said 等你体验: say what it is.
		w.Reason = needReason(w, "已完成", "AgentRelay 执行")
		_, err = db.ExecContext(ctx, "UPDATE team_task SET reason=? WHERE id=? AND state='pending'", w.Reason, w.ID)
	}
	return err
}

// ---- 只读交付的下一步 (v27 17a ⑥⑪⑫): a read-only answer that did not do
// everything offers its ways to go on as one of the butler's asks: the
// detail page's 要你定, the bench's 先问你 and the phone's 选做法 all choose
// on it. A way taken ends the need and the butler recommends who does
// it; 就这样 ends it (a research report is kept, 收下).

// ReadKey is the key of need task's ask for its version at step.
func readKey(task, step int64) string { return fmt.Sprintf("readask-%d-%d", task, step) }

// readOptions are the buttons of a read-only answer's ask: one per way it
// offers (or 按建议做 for its advice), then 就这样.
func readOptions(p *Product) []string {
	var out []string
	for _, c := range p.Choices {
		t := c.Title
		if utf8.RuneCountInString(t) <= 3 {
			t = "按 " + t + " 做"
		}
		out = append(out, clipRunes(t, 14))
	}
	if len(out) == 0 && len(p.Advice) > 0 {
		out = append(out, "按报告的建议做")
	}
	if len(out) == 0 {
		return nil
	}
	return append(out, "就这样")
}

// ReadAsk is the open ask of need w's read-only answer, made once (nil
// when it offers nothing, or is not a read-only answer waiting). It is
// not posted by itself: the phone's 选做法 posts it.
func ReadAsk(ctx context.Context, db *sql.DB, w *Work, products []Product) (*BNote, error) {
	if !readOnly(w) || w.State != "pending" || len(products) == 0 {
		return nil, nil
	}
	p := products[len(products)-1]
	if p.Step != w.Step.ID || p.Verdict != "已完成" {
		return nil, nil
	}
	opts := readOptions(&p)
	if opts == nil {
		return nil, nil
	}
	var b strings.Builder
	fmt.Fprintf(&b, "%s %s交上来了，只读，没改任何文件。", Code(w.ID), clipRunes(w.Title, 24))
	for _, c := range p.Choices {
		b.WriteString("\n" + c.Title)
		if c.Desc != "" {
			b.WriteString(" " + c.Desc)
		}
		if c.Tag != "" {
			b.WriteString("（" + c.Tag + "）")
		}
	}
	if len(p.Choices) == 0 {
		b.WriteString("\n报告里的建议：" + clipRunes(strings.Join(p.Advice, "；"), 200))
	}
	b.WriteString("\n选了以后，我再推荐谁来做；动手前先把要动的清单给你看。")
	n := BNote{Team: w.TeamID, Task: w.ID, Kind: "ask", Key: readKey(w.ID, w.Step.ID), Text: b.String(), Options: opts, At: time.Now().UnixMilli()}
	if _, err := addNote(ctx, db, &n); err != nil {
		return nil, err
	}
	// Made here, posted only when asked for (选做法).
	if _, err := db.ExecContext(ctx, "UPDATE butler_note SET posted_at=? WHERE key=? AND posted_at=0", time.Now().UnixMilli(), n.Key); err != nil {
		return nil, err
	}
	got, err := scanNote(db.QueryRowContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE key=?", n.Key))
	if err != nil {
		return nil, err
	}
	return &got, nil
}

// ReadAskOf is ReadAsk for task, as the phone's 选做法 asks for it.
func ReadAskOf(ctx context.Context, db *sql.DB, env Env, task int64) (*BNote, error) {
	w, err := load(ctx, db, task)
	if err != nil {
		return nil, err
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return nil, err
	}
	return ReadAsk(ctx, db, w, products)
}

// chooseRead carries out choice on read-only answer n's ask: the need
// ends (a research report is kept); text says what happened.
func chooseRead(ctx context.Context, db *sql.DB, env Env, n BNote, choice int) (string, error) {
	w, err := load(ctx, db, n.Task)
	if err != nil {
		return "", err
	}
	if w.State != "pending" {
		return Code(w.ID) + " 已经处理过了。", nil
	}
	req := "butler-ask-" + strconv.FormatInt(n.ID, 10)
	if research(w) {
		d, err := DecideProduct(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "approve", Request: req, Channel: "console"})
		if err != nil {
			return "", err
		}
		if n.Options[choice] == "就这样" {
			return d.Text, nil
		}
	} else if err := Act(ctx, db, env, w.TeamID, Action{Task: w.ID, Revision: w.Revision, Kind: "close", Request: req}); err != nil {
		return "", err
	}
	if n.Options[choice] == "就这样" {
		return "好，就这样：" + Code(w.ID) + " 结束了，报告和记录都留着。", nil
	}
	return "好，" + n.Options[choice] + "：" + Code(w.ID) + " 这一步结束了。", nil
}

// ReadGoal is the sentence the butler recommends for after choice on ask
// n of a read-only answer ("" for 就这样, or any other ask).
func ReadGoal(ctx context.Context, db *sql.DB, env Env, n BNote, choice int) string {
	if id := answerRec(n); id > 0 {
		r, err := RecByID(ctx, db, id)
		if err != nil || r.Plan == nil || choice < 0 || choice >= len(r.Plan.Options) {
			return ""
		}
		return r.Plan.Options[choice].Goal
	}
	if !strings.HasPrefix(n.Key, "readask-") || choice < 0 || choice >= len(n.Options) || n.Options[choice] == "就这样" {
		return ""
	}
	w, err := load(ctx, db, n.Task)
	if err != nil {
		return ""
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil || len(products) == 0 {
		return ""
	}
	p := products[len(products)-1]
	what := ""
	if choice < len(p.Choices) {
		c := p.Choices[choice]
		what = "按「" + c.Title + "」做"
		if c.Desc != "" {
			what += "：" + c.Desc
		}
	} else {
		what = "按报告里的建议做：" + strings.Join(p.Advice, "；")
	}
	goal := fmt.Sprintf("接着 %s（%s）%s。报告在 %s。动手前先把要动的东西列成清单给我看。", Code(w.ID), clipRunes(oneLine(w.Goal), 60), what, p.Path)
	return clipRunes(oneLine(goal), MaxGoal)
}

// StaleReadAsks closes the asks of read-only answers whose need went on
// some other way (ended, cancelled, sent back with feedback).
func StaleReadAsks(ctx context.Context, db *sql.DB) error {
	now := time.Now().UnixMilli()
	_, err := db.ExecContext(ctx, `UPDATE butler_note SET state='closed',answer='这件已经处理过了。',ended_at=? WHERE kind='ask' AND state='open' AND key LIKE 'readask-%'
 AND NOT EXISTS(SELECT 1 FROM team_task t WHERE t.id=butler_note.task_id AND t.state='pending' AND butler_note.key='readask-'||t.id||'-'||(SELECT MAX(id) FROM team_step WHERE task_id=t.id))`, now)
	if err != nil {
		return err
	}
	// An answer decided on the Mac (or dropped) is no longer asked.
	_, err = db.ExecContext(ctx, `UPDATE butler_note SET state='closed',answer='这件已经处理过了。',ended_at=? WHERE kind='ask' AND state='open' AND key LIKE 'answerask-%'
 AND NOT EXISTS(SELECT 1 FROM butler_rec r WHERE 'answerask-'||r.id=butler_note.key AND r.state='ready')`, now)
	return err
}

// Took is who did a step, when, and what it used (谁做的).
type Took struct {
	Started int64   `json:"started"`
	Ended   int64   `json:"ended"`
	Credits float64 `json:"credits"`
	Tool    string  `json:"tool"`
}

// tookOf is step's dispatches: the first start, the last end, the credits.
func tookOf(ctx context.Context, q querier, step int64) (*Took, error) {
	var t Took
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*),COALESCE(MIN(NULLIF(r.started_at,0)),0),COALESCE(MAX(r.ended_at),0),COALESCE(SUM(r.credits),0),COALESCE(MAX(r.tool),'')
 FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id WHERE a.step_id=?`, step).Scan(&n, &t.Started, &t.Ended, &t.Credits, &t.Tool)
	if err != nil || n == 0 {
		return nil, err
	}
	return &t, nil
}

// readDone splits a read-only answer's self-test into what was done and
// what was not (做到没有); "nothing broken" checks are left out.
func readDone(p *Product) (done, not []string) {
	clean := func(s string) string {
		s = strings.TrimPrefix(strings.TrimPrefix(s, "做到用户说的："), "回答用户问的：")
		return clipRunes(oneLine(s), 60)
	}
	broken := func(s string) bool { return strings.Contains(s, "改坏") || strings.Contains(s, "只读") }
	for _, c := range p.Tested {
		if !broken(c.Item) && c.Result == Measured {
			done = append(done, clean(c.Item))
		}
	}
	for _, c := range p.Untested {
		if !broken(c.Item) {
			not = append(not, clean(c.Item))
		}
	}
	return done, not
}

// answerLines is a butler's answer for the phone: a Markdown table as a
// line a row (at most 8), anything else as it is (clipped).
func answerLines(md string) string {
	var out []string
	rows := 0
	for _, l := range strings.Split(strings.ReplaceAll(md, "\r\n", "\n"), "\n") {
		t := strings.TrimSpace(l)
		if !strings.HasPrefix(t, "|") {
			if t != "" && rows == 0 {
				out = append(out, t)
			}
			continue
		}
		cs := cells(t)
		if len(cs) == 0 || strings.Trim(strings.Join(cs, ""), "-: ") == "" {
			continue
		}
		if rows++; rows == 1 {
			continue // the head
		}
		if rows > 9 {
			out = append(out, "……")
			break
		}
		line := "· " + strings.Trim(cs[0], "`")
		if len(cs) > 1 {
			line += "：" + strings.Join(cs[1:], "，")
		}
		out = append(out, strings.ReplaceAll(line, "`", ""))
	}
	return clipRunes(strings.Join(out, "\n"), 900)
}

// AnswerAsk is the ask of a butler's own answer (管家直接答) with ways to
// go on, for the phone (⑪): made and marked posted once; nil when the
// answer offers none or was decided.
func AnswerAsk(ctx context.Context, db *sql.DB, r Rec) (*BNote, error) {
	if r.Plan == nil || r.Plan.Flow != FlowAnswer || len(r.Plan.Options) == 0 || r.State != "ready" {
		return nil, nil
	}
	var b strings.Builder
	if r.Plan.Ask != "" {
		b.WriteString(r.Plan.Ask)
	} else {
		b.WriteString("剩下的怎么做？")
	}
	var opts []string
	for _, o := range r.Plan.Options {
		fmt.Fprintf(&b, "\n%s", o.Title)
		if o.Tag != "" {
			b.WriteString("（" + o.Tag + "）")
		}
		if o.Desc != "" {
			b.WriteString("：" + o.Desc)
		}
		opts = append(opts, o.Button)
	}
	b.WriteString("\n选了以后，我再推荐谁来做；动手前先把要动的清单给你看。")
	now := time.Now().UnixMilli()
	n := BNote{Team: r.Team, Kind: "ask", Key: fmt.Sprintf("answerask-%d", r.ID), Text: b.String(), Options: opts, At: now}
	if _, err := addNote(ctx, db, &n); err != nil {
		return nil, err
	}
	if _, err := db.ExecContext(ctx, "UPDATE butler_note SET posted_at=? WHERE key=? AND posted_at=0", now, n.Key); err != nil {
		return nil, err
	}
	got, err := scanNote(db.QueryRowContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE key=?", n.Key))
	return &got, err
}

// answerRec is the recommendation an answer's ask is of (0 for another).
func answerRec(n BNote) int64 {
	id, _ := strconv.ParseInt(strings.TrimPrefix(n.Key, "answerask-"), 10, 64)
	if !strings.HasPrefix(n.Key, "answerask-") {
		return 0
	}
	return id
}

// ---- 任务详情页做成一段对话 (v28 18a): a sentence said on a task's page
// goes to the butler about that task; its answers and recommendations
// are part of the task's conversation.

// TaskContext is what the butler is told about task when the owner asks
// about it on the task's page: the words, where it is, what was handed in
// (the report, clipped). "" when there is no such task.
func TaskContext(ctx context.Context, db *sql.DB, task int64) string {
	w, err := load(ctx, db, task)
	if err != nil {
		return ""
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n## 用户是在 %s 的详情页里说的\n- 这件活：%s\n- 用户当初的话：%s\n- 走的流程：%s，现在：%s\n", Code(w.ID), w.Title, clipRunes(oneLine(w.Goal), 300), NeedFlowNames[needFlowOr(w.NeedFlow)], w.Label)
	var path string
	_ = db.QueryRowContext(ctx, "SELECT path FROM team_artifact WHERE task_id=? AND kind='report' AND late=0 ORDER BY id DESC LIMIT 1", task).Scan(&path)
	var handoff string
	_ = db.QueryRowContext(ctx, "SELECT handoff FROM ai_team WHERE id=?", w.TeamID).Scan(&handoff)
	if path != "" && handoff != "" {
		if _, raw, _, err := ReadFile(handoff, path); err == nil {
			fmt.Fprintf(&b, "- 交上来的报告（%s）：\n\n%s\n", filepath.Join(handoff, path), clipRunes(reportBody(string(raw)), 4000))
		}
	}
	b.WriteString("用户的话是接着这件活说的：答的时候说清和这件活的关系；要改做法、接着做的，按这件活交上来的东西推荐。\n")
	return b.String()
}

// RecFromTask marks recommendation id as asked about task.
func RecFromTask(ctx context.Context, db *sql.DB, id, task int64) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_rec SET task_from=? WHERE id=?", task, id)
	return err
}

// NoteForTask marks question id as asked about task.
func NoteForTask(ctx context.Context, db *sql.DB, id, task int64) error {
	_, err := db.ExecContext(ctx, "UPDATE butler_note SET task_id=? WHERE id=? AND kind='qa'", task, id)
	return err
}

// Talk is a task's conversation with the butler: the questions asked on
// its page and the recommendations made from it, oldest first.
type Talk struct {
	Notes []BNote `json:"notes"`
	Recs  []Rec   `json:"recs"`
}

// TalkOf is task's conversation (Talk).
func TalkOf(ctx context.Context, db *sql.DB, teamID, task int64) (Talk, error) {
	t := Talk{Notes: []BNote{}, Recs: []Rec{}}
	ns, err := notes(ctx, db, "team_id=? AND task_id=? AND kind='qa' ORDER BY id", teamID, task)
	if err != nil {
		return t, err
	}
	t.Notes = append(t.Notes, ns...)
	tm, err := teamByID(ctx, db, teamID)
	if err != nil {
		return t, err
	}
	rows, err := db.QueryContext(ctx, "SELECT "+recCols+" FROM butler_rec WHERE team_id=? AND task_from=? ORDER BY id", teamID, task)
	if err != nil {
		return t, err
	}
	defer rows.Close()
	for rows.Next() {
		r, err := scanRec(rows)
		if err != nil {
			return t, err
		}
		if r.Plan != nil && r.State == "ready" {
			fitPlan(tm, r.Plan)
		}
		t.Recs = append(t.Recs, r)
	}
	return t, rows.Err()
}

// TaskGoal is what the owner said on w's page as a sentence the butler
// recommends for: what it is about first.
func TaskGoal(w *Work, said string) string {
	return clipRunes(oneLine(fmt.Sprintf("接着 %s（%s）：%s", Code(w.ID), clipRunes(oneLine(w.Goal), 60), said)), MaxGoal)
}

// CustomNoIDE says why a member on the custom model name cannot work in a
// team that wants the work seen in the IDE, and the two ways out.
func CustomNoIDE(name string) string {
	return "这个团队要求在 IDE 里实时看到过程，「" + name + "」没有 IDE，这位成员接不了活。请在「团队设置」里关掉「要求在 IDE 里实时看到过程」，或把这位成员换成 Kiro。"
}
