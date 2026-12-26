package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Create records a task from a handoff note the owner previewed and,
// unless it is a draft, publishes the package. The same acceptance again
// opens the original task (existing=true).
func Create(ctx context.Context, db *sql.DB, env Env, in Intake, read func() (string, []byte, string, error)) (int64, bool, error) {
	if !requestRE.MatchString(in.Request) {
		return 0, false, Invalid("请求无效，请刷新页面后重试。")
	}
	// A repeated request opens what it created, whatever changed since.
	if id, ok, err := requested(ctx, db, in.Request); ok || err != nil {
		return id, ok, err
	}
	if err := in.clean(); err != nil {
		return 0, false, err
	}
	if err := env.Folder(); err != nil {
		return 0, false, err
	}
	rel, _, sum, err := read()
	if err != nil {
		return 0, false, err
	}
	if in.SHA != sum {
		return 0, false, Invalid("送验单在预览之后改过，请重新读取并核对。")
	}
	t := newTask{in: in, rel: rel, sum: sum, kind: "commit", check: "pending", sourceKind: "note", basisKey: in.Basis}
	if in.Version == "" {
		t.in.Version, t.kind, t.in.Local = "sha256:"+sum, "digest", false
	}
	if t.in.Local {
		t.check = "local"
	}
	t.text = "接收送验单 " + rel + "，送验版本 " + short(t.in.Version) + "，第 " + fmt.Sprint(in.Round) + " 轮"
	return create(ctx, db, env, t)
}

// CommitIntake creates a task from a local commit the owner picked
// (验证已有成果 → 本地提交). The console resolves the commit in the
// project's own repository (Subject, At); nothing else about it is typed.
type CommitIntake struct {
	TeamID   int64  `json:"team"`
	ModuleID int64  `json:"module"`
	MemberID int64  `json:"member"`
	Commit   string `json:"commit"` // full commit
	Branch   string `json:"branch"` // "" when it was picked off a detached HEAD
	Goal     string `json:"goal"`
	// Manual: the owner starts it in the IDE (生成 IDE 交接指令).
	Manual    bool       `json:"manual"`
	Draft     bool       `json:"draft"`
	Request   string     `json:"request"`
	Materials []Material `json:"materials"`
	// Set by the console from git, never by the page.
	Subject string `json:"-"`
	At      int64  `json:"-"`
	// Dirty is how many files of the work tree were not committed when
	// the task was made (they are not in the snapshot).
	Dirty int `json:"-"`
}

// Material is a file the owner attached to the goal, already saved in the
// handoff folder (SaveUpload).
type Material struct {
	Path string `json:"path"`
	SHA  string `json:"sha256"`
	Size int64  `json:"size"`
}

// MaxGoal bounds the goal the owner types.
const MaxGoal = 2000

// CreateCommit records a task for a local commit. The source snapshot is
// written by AgentRelay from these fields (no note to parse); the round is
// the next one of the branch, or the one of the same commit and goal sent
// before (which then opens that task).
func CreateCommit(ctx context.Context, db *sql.DB, env Env, c CommitIntake) (int64, bool, error) {
	if !requestRE.MatchString(c.Request) {
		return 0, false, Invalid("请求无效，请刷新页面后重试。")
	}
	if id, ok, err := requested(ctx, db, c.Request); ok || err != nil {
		return id, ok, err
	}
	c.Commit = strings.ToLower(strings.TrimSpace(c.Commit))
	c.Goal = strings.TrimSpace(strings.ReplaceAll(c.Goal, "\r\n", "\n"))
	if !fullCommitRE.MatchString(c.Commit) {
		return 0, false, Invalid("请从列表里选一个提交。")
	}
	if c.Goal == "" || utf8.RuneCountInString(c.Goal) > MaxGoal {
		return 0, false, Invalid(fmt.Sprintf("请写一句想验收什么，最多 %d 个字。", MaxGoal))
	}
	if len(c.Materials) > maxMaterials {
		return 0, false, Invalid(fmt.Sprintf("附件最多 %d 个。", maxMaterials))
	}
	subject := oneLine(c.Subject)
	if subject == "" {
		subject = "提交 " + short(c.Commit)
	}
	source := "本地提交"
	if b := oneLine(c.Branch); b != "" {
		source += " · " + b
	}
	in := Intake{TeamID: c.TeamID, ModuleID: c.ModuleID, MemberID: c.MemberID, Title: clipRunes(subject, 64), Source: clipRunes(source, 120),
		Version: c.Commit, Basis: clipRunes(oneLine(c.Goal), 200), Round: 1, Deliverables: []string{clipRunes(short(c.Commit)+" "+subject, 200)},
		Draft: c.Draft, Request: c.Request, Local: true, Manual: c.Manual}
	if err := in.clean(); err != nil {
		return 0, false, err
	}
	if err := env.Folder(); err != nil {
		return 0, false, err
	}
	for i, m := range c.Materials {
		if err := checkMaterial(env, c.Request, m); err != nil {
			return 0, false, err
		}
		c.Materials[i].Path = m.Path
	}
	t := newTask{in: in, kind: "commit", check: "local", sourceKind: "commit", goal: c.Goal, branch: oneLine(c.Branch), commitAt: c.At,
		roundAuto: true, basisKey: c.Goal, materials: c.Materials}
	w := &Work{Title: in.Title, Source: in.Source, Version: in.Version, Branch: t.branch, CommitAt: c.At, Goal: c.Goal, Deliverables: in.Deliverables}
	t.sum = digest([]byte(commitSource(w, c.Materials)))
	t.text = "验证本地提交 " + short(c.Commit) + "（" + subject + "）"
	if c.Dirty > 0 {
		t.text += fmt.Sprintf("，工作区里另有 %d 个文件没有提交，不在这次范围", c.Dirty)
	}
	return create(ctx, db, env, t)
}

func clipRunes(s string, n int) string {
	if utf8.RuneCountInString(s) <= n {
		return s
	}
	return string([]rune(s)[:n-1]) + "…"
}

// requested is the task a request ID already created.
func requested(ctx context.Context, q querier, request string) (int64, bool, error) {
	var seen int64
	err := q.QueryRowContext(ctx, "SELECT task_id FROM team_event WHERE source_event=?", request).Scan(&seen)
	if err == nil {
		return seen, true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return 0, false, err
}

// newTask is one task about to be recorded.
type newTask struct {
	in          Intake
	rel, sum    string // the note's path in the handoff folder ("" for a commit) and the source's SHA-256
	kind, check string // version_kind and version_check
	sourceKind  string
	goal        string
	branch      string
	commitAt    int64
	// roundAuto: the round is the next one of the source (a commit), or
	// the one of the same version and goal sent before.
	roundAuto bool
	basisKey  string // the basis in the identity (the whole goal of a commit)
	materials []Material
	text      string // the created event, before the reviewer
	// role, stepKind, stepInput and flow of the first step: an
	// acceptance's reviewer by default (a need: the product member's
	// first design).
	role, stepKind, stepInput string
	flow                      int
	// needFlow is a need's flow (feature when empty); needGuess the flow
	// the console picked from the words ("" when unknown).
	needFlow, needGuess string
	// models are the models and efforts picked for this task's members,
	// by role (team_task.member_models; "" when none).
	models string
}

func create(ctx context.Context, db *sql.DB, env Env, t newTask) (int64, bool, error) {
	in := t.in
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	if id, ok, err := requested(ctx, tx, in.Request); ok || err != nil {
		return id, ok, err
	}
	if t.roundAuto {
		var r int
		err := tx.QueryRowContext(ctx, `SELECT round FROM team_task WHERE team_id=? AND module_id=? AND source_kind=? AND source=? AND version=? AND goal=?
 ORDER BY id DESC LIMIT 1`, in.TeamID, in.ModuleID, t.sourceKind, in.Source, in.Version, t.goal).Scan(&r)
		switch {
		case err == nil:
			in.Round = r
		case errors.Is(err, sql.ErrNoRows):
			if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(round),0)+1 FROM team_task WHERE team_id=? AND module_id=? AND source=?",
				in.TeamID, in.ModuleID, in.Source).Scan(&in.Round); err != nil {
				return 0, false, err
			}
			if in.Round > 999 {
				return 0, false, Invalid("这个分支已经送验了 999 轮，请换一个分支或清理旧任务。")
			}
		default:
			return 0, false, err
		}
	}
	key := Dedupe(in.TeamID, in.ModuleID, in.Source, in.Version, t.basisKey, in.Round)
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT id FROM team_task WHERE dedupe=? AND state<>'cancelled'", key).Scan(&id); err == nil {
		return id, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
	// A cancelled acceptance may be sent again; the new task names it.
	var replaces int64
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(id),0) FROM team_task WHERE dedupe=? AND state='cancelled'", key).Scan(&replaces); err != nil {
		return 0, false, err
	}
	a, err := memberIn(ctx, tx, in.TeamID, in.ModuleID, in.MemberID)
	if err != nil {
		return 0, false, err
	}
	role, stepKind, stepInput, flow, stepRound := "qa", "acceptance", in.Version, FlowAcceptance, in.Round
	if t.role != "" {
		role, stepKind, stepInput, flow, stepRound = t.role, t.stepKind, t.stepInput, t.flow, 1
	}
	if a == nil || a.Role != role {
		if role == "product" {
			return 0, false, Invalid("请选择这个模块里的产品成员。")
		}
		if role == "dev" {
			return 0, false, Invalid("这个模块还没有研发成员。")
		}
		if role == "research" {
			return 0, false, Invalid("这个模块还没有调研成员。")
		}
		return 0, false, Invalid("请选择这个模块里的独立验收成员。")
	}
	if env.Member != nil {
		// Checked as it will run: with the model picked for this task.
		run := *a
		if t.models != "" {
			var all map[string]RoleModel
			if json.Unmarshal([]byte(t.models), &all) == nil {
				run = withModel(run, all[a.Role])
			}
		}
		if p := env.Member(ctx, run); p != "" {
			return 0, false, Invalid(p)
		}
	}
	// A team that wants the work seen in the IDE only hands over by hand.
	var visible bool
	if err := tx.QueryRowContext(ctx, "SELECT ide_visible FROM ai_team WHERE id=?", in.TeamID).Scan(&visible); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return 0, false, Invalid("找不到这个团队，请刷新。")
		}
		return 0, false, err
	}
	mode := "auto"
	if in.Manual || visible {
		mode = "manual"
	}
	snap, _ := json.Marshal(a)
	items, _ := json.Marshal(in.Deliverables)
	state := "review"
	if in.Draft {
		state = "draft"
	}
	now := env.now()
	var prev any
	if replaces != 0 {
		prev = replaces
	}
	r, err := tx.ExecContext(ctx, `INSERT INTO team_task(team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,replaces,state,
 source_kind,need_flow,need_guess,goal,branch,commit_at,mode,member_models,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, in.TeamID, in.ModuleID, in.Title, in.Source, t.rel, t.sum, in.Version, t.kind, t.check, in.Basis, in.Round, flow,
		string(items), key, prev, state, t.sourceKind, needFlowOr(t.needFlow), t.needGuess, t.goal, t.branch, t.commitAt, mode, t.models, now, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			// Another request created the same acceptance first.
			if e := db.QueryRowContext(ctx, "SELECT id FROM team_task WHERE dedupe=? AND state<>'cancelled'", key).Scan(&id); e == nil {
				return id, true, nil
			}
		}
		return 0, false, err
	}
	id, _ = r.LastInsertId()
	r, err = tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`, id, stepKind, a.ID, string(snap), stepRound, stepInput)
	if err != nil {
		return 0, false, err
	}
	step, _ := r.LastInsertId()
	for _, m := range t.materials {
		if err := artifact(ctx, tx, id, 0, 0, "material", m.Path, m.SHA, m.Size, "manual", false, now); err != nil {
			return 0, false, err
		}
	}
	text := t.text
	if t.sourceKind == "commit" {
		text += "，第 " + fmt.Sprint(in.Round) + " 轮"
	}
	if t.sourceKind == "need" {
		text = strings.Replace(strings.Replace(text, "交给产品成员", "交给产品成员「"+a.Name+"」", 1), "交给研发成员", "交给研发成员「"+a.Name+"」", 1) + "。"
	} else {
		text += "，验收人「" + a.Name + "」。"
	}
	if mode == "manual" {
		text += "在 IDE 里手动开始：AgentRelay 只生成交接指令，不在后台派发。"
	}
	if replaces != 0 {
		text += "同一版本的 " + Code(replaces) + " 已取消，这是重新送验。"
	}
	if in.Draft {
		text = "存为草稿：" + text
	}
	if err := event(ctx, tx, id, step, 0, "created", in.Request, text, now); err != nil {
		return 0, false, err
	}
	if !in.Draft {
		if err := newAttempt(ctx, tx, id, step, now); err != nil {
			return 0, false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return 0, false, err
	}
	if !in.Draft {
		prepare(ctx, db, env, id)
	}
	return id, false, nil
}

// commitSource is the source snapshot of a commit task, written by
// AgentRelay: what was picked, the goal as typed and the attachments. The
// same task always gives the same text (prepare writes it again).
func commitSource(w *Work, materials []Material) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("# 验证已有成果 · %s", w.Title)
	p("")
	p("> AgentRelay 根据用户在控制台里选的本地提交生成，不是研发写的送验单。")
	p("")
	p("- 来源：%s", w.Source)
	if w.Branch != "" {
		p("- 分支：%s", w.Branch)
	}
	p("- 提交：%s", w.Version)
	if w.CommitAt > 0 {
		p("- 提交时间：%s", time.UnixMilli(w.CommitAt).Format("2006-01-02 15:04 -0700"))
	}
	p("- 提交说明：%s", strings.TrimPrefix(w.Deliverables[0], short(w.Version)+" "))
	p("- 核对范围：只核对本地版本，没有核对远端；工作区里没有提交的改动不在范围内。")
	p("")
	p("## 验收目标")
	p("")
	for _, l := range strings.Split(w.Goal, "\n") {
		p("> %s", strings.TrimRight(l, " \t"))
	}
	if len(materials) > 0 {
		p("")
		p("## 附件")
		p("")
		for _, m := range materials {
			p("- %s（%d 字节，SHA-256 %s）", m.Path, m.Size, m.SHA[:12])
		}
	}
	return b.String()
}
