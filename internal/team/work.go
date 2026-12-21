package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

// Collaboration tasks: an existing handoff note is accepted and an
// acceptance package is published for an independent reviewer. P2.1
// carried it to the reviewer's IDE session by hand; since P2.2 the team
// runner (internal/teamrun) dispatches it into the member's own session and
// collects the report (dispatch.go). Nothing in this file starts, wakes or
// calls an AI; copying an instruction is recorded, never run.
//
// Task states: draft → review (待核对) → ready (自动开始) → running (执行中)
// → pending (待处理) → closed, plus waiting (等待报告: a manual handoff, or
// a turn that ended without a usable report), unclear (待核对: sent, the
// outcome unknown), paused and cancelled.

// FlowAcceptance is the version of the flow this code runs.
const FlowAcceptance = 1

// States that still hold a member, a module or a team.
const activeSQL = "('draft','review','ready','running','waiting','unclear','pending','paused')"

type Work struct {
	ID           int64    `json:"id"`
	Code         string   `json:"code"`
	TeamID       int64    `json:"team"`
	ModuleID     int64    `json:"module"`
	Module       string   `json:"module_name"`
	Title        string   `json:"title"`
	Source       string   `json:"source"`
	SourceFile   string   `json:"source_file"`
	SourceSHA    string   `json:"source_sha"`
	Version      string   `json:"version"`
	VersionKind  string   `json:"version_kind"`
	VersionCheck string   `json:"version_check"`
	Basis        string   `json:"basis"`
	Round        int      `json:"round"`
	Flow         int      `json:"flow"`
	Deliverables []string `json:"deliverables"`
	State        string   `json:"state"`
	PausedFrom   string   `json:"paused_from"`
	Reason       string   `json:"reason"`
	// Hold: in 自动开始, the task could not start and waits for the owner's
	// 再试一次 (a queue behind another task's run does not hold).
	Hold     bool  `json:"hold"`
	Revision int64 `json:"revision"`
	Created  int64 `json:"created"`
	Updated  int64 `json:"updated"`
	Step     *Step `json:"step"`
	// Replaces is the cancelled task of the same acceptance this one
	// sends again (0 when none).
	Replaces int64 `json:"replaces"`
	// Run is the latest dispatch of the task, nil when none.
	Run *Run `json:"run"`
	// Events and Artifacts are always lists in a detail (empty for a draft).
	Events    []Event    `json:"events"`
	Artifacts []Artifact `json:"artifacts"`
	// Detail only: where the package and report live, and the text to copy.
	Handoff     string `json:"handoff,omitempty"`
	Package     string `json:"package,omitempty"`
	Report      string `json:"report,omitempty"`
	Instruction string `json:"instruction,omitempty"`
}

type Step struct {
	ID       int64    `json:"id"`
	Kind     string   `json:"kind"`
	MemberID int64    `json:"member_id"`
	Member   Member   `json:"member"`
	Round    int      `json:"round"`
	Input    string   `json:"input_version"`
	State    string   `json:"state"`
	Attempt  *Attempt `json:"attempt"`
}

type Attempt struct {
	ID    int64  `json:"id"`
	N     int    `json:"n"`
	Mode  string `json:"mode"`
	State string `json:"state"`
}

type Event struct {
	ID   int64  `json:"id"`
	Kind string `json:"kind"`
	Text string `json:"text"`
	At   int64  `json:"at"`
}

type Artifact struct {
	ID     int64  `json:"id"`
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	SHA    string `json:"sha256"`
	Size   int64  `json:"size"`
	Origin string `json:"origin"`
	Late   bool   `json:"late"`
	At     int64  `json:"at"`
}

// Env is what a task needs from outside: the team's handoff folder, the
// places it must keep out of, the clock, and a live check of a member
// (models, tools) that must not start anything.
type Env struct {
	Handoff string
	Places  Places
	Now     func() time.Time
	// Member checks the member's current configuration ("" is usable).
	Member func(context.Context, Member) string
}

func (e Env) now() int64 {
	if e.Now == nil {
		return time.Now().UnixMilli()
	}
	return e.Now().UnixMilli()
}

// Folder checks the handoff folder before a read or write.
func (e Env) Folder() error {
	if p := HandoffProblem(e.Handoff, e.Places); p != "" {
		return Invalid(p + "请在「团队设置」里重新选择交接目录。")
	}
	return nil
}

// Intake creates a task from a handoff note the owner previewed.
type Intake struct {
	TeamID       int64    `json:"team"`
	ModuleID     int64    `json:"module"`
	MemberID     int64    `json:"member"`
	File         string   `json:"file"`
	SHA          string   `json:"sha256"`
	Title        string   `json:"title"`
	Source       string   `json:"source"`
	Version      string   `json:"version"`
	Basis        string   `json:"basis"`
	Round        int      `json:"round"`
	Deliverables []string `json:"deliverables"`
	Draft        bool     `json:"draft"`
	Request      string   `json:"request"`
	// Local is set by the caller when the commit was found in the
	// project's own repository; the remote stays unverified.
	Local bool `json:"-"`
}

var (
	fullCommitRE = regexp.MustCompile(`^[0-9a-f]{40}$|^[0-9a-f]{64}$`)
	requestRE    = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
)

// Code is the short name shown for a task.
func Code(id int64) string { return fmt.Sprintf("T-%d", id) }

// Dedupe is the identity of one acceptance: team, module, the stable work
// item, the version handed over, the acceptance basis and the round. File
// names, times, absolute paths and clicks are not part of it.
func Dedupe(teamID, moduleID int64, source, version, basis string, round int) string {
	norm := func(s string) string { return strings.ToLower(strings.Join(strings.Fields(s), " ")) }
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%d\x00%s\x00%s\x00%s\x00%d\x00%d", teamID, moduleID, norm(source), strings.ToLower(version), norm(basis), round, FlowAcceptance)))
	return hex.EncodeToString(sum[:])
}

// oneLine turns line breaks, tabs and other control characters into
// spaces: a field is one line of the package, never a heading of its own.
func oneLine(s string) string {
	return strings.Join(strings.Fields(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || r == '\u2028' || r == '\u2029' {
			return ' '
		}
		return r
	}, s)), " ")
}

func (in *Intake) clean() error {
	in.Title, in.Source, in.Basis = strings.TrimSpace(in.Title), oneLine(in.Source), oneLine(in.Basis)
	in.Version = strings.ToLower(strings.TrimSpace(in.Version))
	if !label(in.Title) {
		return Invalid("请填写任务名称，最多 64 个字。")
	}
	if in.Source == "" || utf8.RuneCountInString(in.Source) > 120 {
		return Invalid("请填写工作项来源（例如 PR 编号），最多 120 个字。")
	}
	if in.Basis == "" || utf8.RuneCountInString(in.Basis) > 200 {
		return Invalid("请填写验收依据及其版本，最多 200 个字。")
	}
	if in.Round < 1 || in.Round > 999 {
		return Invalid("请填写送验轮次（1–999）。")
	}
	if in.Version != "" && !fullCommitRE.MatchString(in.Version) {
		return Invalid("送验版本请填写完整提交号（40 位），或留空改用送验单内容摘要。")
	}
	if !requestRE.MatchString(in.Request) {
		return Invalid("请求无效，请刷新页面后重试。")
	}
	var items []string
	for _, d := range in.Deliverables {
		if d = oneLine(d); d != "" {
			if utf8.RuneCountInString(d) > 200 {
				return Invalid("每项交付物最多 200 个字。")
			}
			items = append(items, d)
		}
	}
	if len(items) == 0 || len(items) > 20 {
		return Invalid("请列出 1–20 项交付物。")
	}
	in.Deliverables = items
	return nil
}

type querier interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
}

// memberIn reads a member of a module of a team, nil when gone.
func memberIn(ctx context.Context, q querier, teamID, moduleID, id int64) (*Member, error) {
	var a Member
	err := q.QueryRowContext(ctx, `SELECT a.id,a.name,a.role,a.deliverable,a.prompt,a.tool,a.session_id,a.model,a.effort,a.per_task,a.daily
 FROM team_member a JOIN team_module m ON m.id=a.module_id WHERE a.id=? AND m.id=? AND m.team_id=?`, id, moduleID, teamID).
		Scan(&a.ID, &a.Name, &a.Role, &a.Deliverable, &a.Prompt, &a.Tool, &a.Session, &a.Model, &a.Effort, &a.PerTask, &a.Daily)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return &a, err
}

// drift says why the member no longer matches the snapshot ("" when the
// role, tool, session, model and effort are the same).
func drift(snap Member, now *Member) string {
	switch {
	case now == nil:
		return "验收成员已被移除。"
	case now.Role != "qa":
		return "验收成员的角色改了，不再是独立验收。"
	case now.Tool != snap.Tool:
		return "验收成员换了 AI 工具。"
	case now.Session != snap.Session:
		return "验收成员的会话绑定改了。"
	case now.Model != snap.Model || now.Effort != snap.Effort:
		return "验收成员的模型或思考强度改了。"
	}
	return ""
}

// Create records a task and, unless it is a draft, publishes the package.
// The same acceptance again opens the original task (existing=true).
func Create(ctx context.Context, db *sql.DB, env Env, in Intake, read func() (string, []byte, string, error)) (int64, bool, error) {
	if !requestRE.MatchString(in.Request) {
		return 0, false, Invalid("请求无效，请刷新页面后重试。")
	}
	// A repeated request opens what it created, whatever changed since.
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT task_id FROM team_event WHERE source_event=?", in.Request).Scan(&seen); err == nil {
		return seen, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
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
	kind := "commit"
	if in.Version == "" {
		in.Version, kind, in.Local = "sha256:"+sum, "digest", false
	}
	check := "pending"
	if in.Local {
		check = "local"
	}
	key := Dedupe(in.TeamID, in.ModuleID, in.Source, in.Version, in.Basis, in.Round)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, err
	}
	defer tx.Rollback()
	var id int64
	if err := tx.QueryRowContext(ctx, "SELECT task_id FROM team_event WHERE source_event=?", in.Request).Scan(&id); err == nil {
		return id, true, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}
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
	if a == nil || a.Role != "qa" {
		return 0, false, Invalid("请选择这个模块里的独立验收成员。")
	}
	if env.Member != nil {
		if p := env.Member(ctx, *a); p != "" {
			return 0, false, Invalid(p)
		}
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
	r, err := tx.ExecContext(ctx, `INSERT INTO team_task(team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,replaces,state,created_at,updated_at)
 VALUES(?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?,?)`, in.TeamID, in.ModuleID, in.Title, in.Source, rel, sum, in.Version, kind, check, in.Basis, in.Round, FlowAcceptance, string(items), key, prev, state, now, now)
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
	r, err = tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`, id, "acceptance", a.ID, string(snap), in.Round, in.Version)
	if err != nil {
		return 0, false, err
	}
	step, _ := r.LastInsertId()
	text := "接收送验单 " + rel + "，送验版本 " + short(in.Version) + "，第 " + fmt.Sprint(in.Round) + " 轮，验收人「" + a.Name + "」。"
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

func short(v string) string {
	v = strings.TrimPrefix(v, "sha256:")
	if len(v) > 7 {
		return v[:7]
	}
	return v
}

func event(ctx context.Context, tx *sql.Tx, task, step, attempt int64, kind, request, text string, at int64) error {
	var src any
	if request != "" {
		src = request
	}
	nz := func(v int64) any {
		if v == 0 {
			return nil
		}
		return v
	}
	_, err := tx.ExecContext(ctx, "INSERT INTO team_event(task_id,step_id,attempt_id,kind,source_event,text,at) VALUES(?,?,?,?,?,?,?)", task, nz(step), nz(attempt), kind, src, text, at)
	return err
}

func newAttempt(ctx context.Context, tx *sql.Tx, task, step int64, now int64) error {
	if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='abandoned' WHERE step_id=? AND state IN ('prepared','started')", step); err != nil {
		return err
	}
	var n int
	if err := tx.QueryRowContext(ctx, "SELECT COALESCE(MAX(n),0)+1 FROM team_attempt WHERE step_id=?", step).Scan(&n); err != nil {
		return err
	}
	// Since P2.2 every new attempt is dispatched by AgentRelay ('auto');
	// 'manual' ones are P2.1's, carried by hand.
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_attempt(step_id,n,mode,state,created_at) VALUES(?,?,'auto','prepared',?)", step, n, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_start' WHERE id=?", step)
	return err
}

// paths of a task's files, relative to the handoff folder.
func dirOf(w *Work) string {
	return filepath.Join("agentrelay", Code(w.ID), fmt.Sprintf("r%d", w.Round))
}
func sourceOf(w *Work) string { return filepath.Join(dirOf(w), "source-handoff.md") }
func packageOf(w *Work) string {
	return filepath.Join(dirOf(w), fmt.Sprintf("package-a%d.md", w.Step.Attempt.ID))
}

// manualReportOf is where a pasted report goes when the task folder
// already has another one at reportOf.
func manualReportOf(w *Work) string {
	return strings.TrimSuffix(reportOf(w), ".md") + "-manual.md"
}

func reportOf(w *Work) string {
	return filepath.Join(dirOf(w), fmt.Sprintf("report-a%d.md", w.Step.Attempt.ID))
}

// pause stops a task's next dispatch for a reason, in the caller's tx.
func pause(ctx context.Context, tx *sql.Tx, id int64, reason string, now int64) error {
	r, err := tx.ExecContext(ctx, `UPDATE team_task SET paused_from=state,state='paused',reason=?,hold=0,revision=revision+1,updated_at=?
 WHERE id=? AND state IN ('review','ready','waiting')`, reason, now, id)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 1 {
		return event(ctx, tx, id, 0, 0, "paused", "", "已暂停："+reason+"恢复前会重新核对输入、权限和会话。", now)
	}
	return nil
}

// prepare checks a task in 待核对 and publishes its source snapshot and
// acceptance package, outside any transaction, then records them. A
// failure leaves the task in 待核对 with the reason; publishing again with
// the same content is verified and recorded.
func prepare(ctx context.Context, db *sql.DB, env Env, id int64) {
	w, err := load(ctx, db, id)
	if err != nil || w.State != "review" || w.Step == nil || w.Step.Attempt == nil {
		return
	}
	fail := func(reason string, stop bool) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return
		}
		defer tx.Rollback()
		now := env.now()
		if stop {
			_ = pause(ctx, tx, id, reason, now)
		} else if r, err := tx.ExecContext(ctx, "UPDATE team_task SET reason=?,updated_at=? WHERE id=? AND state='review' AND reason<>?", reason, now, id, reason); err == nil {
			if n, _ := r.RowsAffected(); n == 1 {
				_ = event(ctx, tx, id, w.Step.ID, w.Step.Attempt.ID, "check_failed", "", "核对没有通过："+reason, now)
			}
		}
		_ = tx.Commit()
	}
	if err := env.Folder(); err != nil {
		fail(err.Error(), false)
		return
	}
	cur, err := memberIn(ctx, db, w.TeamID, w.ModuleID, w.Step.MemberID)
	if err != nil {
		return
	}
	if d := drift(w.Step.Member, cur); d != "" {
		fail(d, true)
		return
	}
	if env.Member != nil {
		if p := env.Member(ctx, *cur); p != "" {
			fail(p, true)
			return
		}
	}
	// The source snapshot pins what the reviewer reads: from the original
	// note the first time (it must still be the previewed content), from
	// the snapshot afterwards.
	var src []byte
	if _, b, sum, err := ReadFile(env.Handoff, sourceOf(w)); err == nil && sum == w.SourceSHA {
		src = b
	} else {
		_, b, sum, err := ReadFile(env.Handoff, w.SourceFile)
		if err != nil {
			fail("读不到送验单："+err.Error(), false)
			return
		}
		if sum != w.SourceSHA {
			fail("送验单在创建任务后改过。改了内容就是新版本，请取消这个任务，用新版本新建。", false)
			return
		}
		src = b
	}
	if _, _, err := Publish(env.Handoff, sourceOf(w), src); err != nil {
		fail("写不进任务目录："+err.Error(), false)
		return
	}
	pkg := packageText(w, env.Handoff, env.Places.Project)
	pkgSum, existed, err := Publish(env.Handoff, packageOf(w), []byte(pkg))
	if err != nil {
		fail("写不进任务目录："+err.Error(), false)
		return
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return
	}
	defer tx.Rollback()
	t := env.now()
	if err := artifact(ctx, tx, id, 0, 0, "source", sourceOf(w), w.SourceSHA, int64(len(src)), "imported", false, t); err != nil {
		return
	}
	if err := artifact(ctx, tx, id, w.Step.ID, w.Step.Attempt.ID, "package", packageOf(w), pkgSum, int64(len(pkg)), "generated", false, t); err != nil {
		return
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state='ready',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='review'", t, id)
	if err != nil {
		return
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return
	}
	text := "已生成验收任务包（尝试 A-" + fmt.Sprint(w.Step.Attempt.ID) + "）。自动开始：验收成员的工具连上、会话空闲时，AgentRelay 在成员的会话里开始。"
	if w.Step.Attempt.Mode == "manual" {
		text = "已生成验收任务包（尝试 A-" + fmt.Sprint(w.Step.Attempt.ID) + "）。这是手动交接的任务：复制交接指令发给验收成员，复制不算派发。"
	}
	if existed {
		text = "核对通过，任务包（尝试 A-" + fmt.Sprint(w.Step.Attempt.ID) + "）内容没有变化，沿用原来的交接指令。"
	}
	if err := event(ctx, tx, id, w.Step.ID, w.Step.Attempt.ID, "packaged", "", text, t); err != nil {
		return
	}
	_ = tx.Commit()
}

func artifact(ctx context.Context, tx *sql.Tx, task, step, attempt int64, kind, path, sum string, size int64, origin string, late bool, at int64) error {
	nz := func(v int64) any {
		if v == 0 {
			return nil
		}
		return v
	}
	_, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO team_artifact(task_id,step_id,attempt_id,kind,path,sha256,size,origin,late,at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
		task, nz(step), nz(attempt), kind, path, sum, size, origin, late, at)
	return err
}

func versionNote(w *Work) string {
	if w.VersionKind == "digest" {
		return "送验单内容摘要，没有提交号"
	}
	if w.VersionCheck == "local" {
		return "本地仓库已找到这个提交，远端版本待核对"
	}
	return "版本待核对"
}

func toolName(t string) string {
	return map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code"}[t]
}

func memberLine(a Member) string {
	model := a.Model
	if model == "" {
		model = "默认模型"
	}
	if a.Effort != "" {
		model += " · " + a.Effort
	}
	session := "专属会话"
	if a.Session != "" {
		session = "会话 " + a.Session
	}
	return toolName(a.Tool) + " · " + model + " · " + session
}

// packageText is the acceptance package. project (an AgentRelay attempt)
// is where the reviewer works, written into the package.
func packageText(w *Work, handoff, project string) string {
	a := w.Step.Member
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	auto := w.Step.Attempt.Mode != "manual"
	p("# 独立验收任务包 · %s · 第 %d 轮", Code(w.ID), w.Round)
	p("")
	if auto {
		p("> AgentRelay 生成。AgentRelay 会在验收成员的会话里自动开始这一步，按团队配置的权限、模型和预算执行；没有自动开始时，也可以复制交接指令手动交接。")
	} else {
		p("> AgentRelay 生成。这是手动交接：复制指令不等于已派发，AgentRelay 不会启动或唤醒任何 AI 会话，也无法强制控制用量。")
	}
	p("")
	p("## 任务")
	p("")
	p("- 任务：%s　%s", Code(w.ID), w.Title)
	p("- 步骤：S-%d（独立验收）", w.Step.ID)
	p("- 尝试：A-%d", w.Step.Attempt.ID)
	p("- 验收人：%s（%s）", a.Name, memberLine(a))
	p("- 工作项：%s", w.Source)
	if auto && project != "" {
		p("- 项目：%s", project)
	}
	p("- 送验版本：%s（%s）", w.Version, versionNote(w))
	p("- 验收依据：%s", w.Basis)
	p("- 流程版本：%d", w.Flow)
	p("")
	p("## 交付物")
	p("")
	for _, d := range w.Deliverables {
		p("- %s", d)
	}
	p("")
	p("## 顺序")
	p("")
	p("1. 先读验收依据（%s），写下检查清单。", w.Basis)
	p("2. 清单写好后，再看研发的送验材料：%s", filepath.Join(handoff, sourceOf(w)))
	p("3. 逐项核对送验版本 %s 是否满足清单，记录问题和复现步骤。", w.Version)
	p("")
	p("## 权限")
	p("")
	if auto && project != "" {
		p("- 只在项目 %s 里读代码、跑命令；会话在上级文件夹打开时，先 cd 到项目里，不读、不改项目以外的文件（交接目录里的任务包和送验材料除外）。", project)
	}
	p("- 只写这份报告：%s", filepath.Join(handoff, reportOf(w)))
	if auto {
		p("- 写不进这个文件时，把报告全文作为这一轮的最后回复，AgentRelay 会替你存进任务目录。")
	}
	p("- 不修改业务代码，不推送，不合并，不批准设计。")
	if auto {
		p("- 要和某个提交（例如 main）做对照时，把它导出到临时目录：`mkdir -p /tmp/<新文件夹> && git -C <项目> archive <提交> | tar -x -C /tmp/<新文件夹>`，在那里跑命令，做完删掉这个文件夹。临时目录可以用 $TMPDIR 或 /tmp。不要用 git worktree、git checkout、git stash，不动项目的 .git。")
	}
	p("- 报告的结论只供负责人核对，不会自动推进任务或触发任何授权。")
	p("")
	p("## 报告格式")
	p("")
	b.WriteString(headerFormat(w))
	return b.String()
}

// headerFormat is the 报告格式 section's text: the header lines a report
// starts with, as the package and the request to fix them give it.
func headerFormat(w *Work) string {
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	p("报告开头保留下面几行（冒号后照填），再写检查清单和逐项结果：")
	p("")
	p("```")
	p("任务：%s", Code(w.ID))
	p("步骤：S-%d", w.Step.ID)
	p("尝试：A-%d", w.Step.Attempt.ID)
	p("验收人：%s", w.Step.Member.Name)
	p("送验版本：%s", w.Version)
	p("结论：%s", strings.Join(verdicts, "、")+" 三个词选一个")
	p("补充：（可选）一句话说明")
	p("```")
	p("")
	p("「结论」这一行只写「通过」「退回」「需要产品决策」中的一个词，不加括号、标点或别的字；要补充说明，另起一行，用「补充：」开头。")
	return b.String()
}

// Prompt is what AgentRelay sends into the member's session when it
// dispatches the task (an auto attempt): the role, the package and the
// report, the same rules as the copied instruction.
func Prompt(w *Work, handoff, project string, m Member) string {
	var b strings.Builder
	fmt.Fprintf(&b, "这是 AgentRelay 自动派发的协作任务 %s（AI 团队「独立验收」步骤），不是主人在 IDE 里发的消息。\n", Code(w.ID))
	if project != "" {
		fmt.Fprintf(&b, "项目：%s。只在这个项目里工作：先 cd 到项目里再跑命令，不读、不改项目以外的文件（交接目录里的任务包和送验材料除外）。\n", project)
	}
	if r := strings.TrimSpace(m.Prompt); r != "" {
		fmt.Fprintf(&b, "\n你的角色（%s）：\n%s\n\n", m.Name, r)
	}
	b.WriteString(instruction(w, handoff))
	b.WriteString("\n写不进报告文件时，把报告全文作为这一轮的最后回复。做完就结束这一轮，不要等主人回复。")
	return b.String()
}

func instruction(w *Work, handoff string) string {
	return fmt.Sprintf("请以独立验收成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 第 %d 轮的独立验收。\n"+
		"先读任务包：%s\n先读验收依据、写检查清单，再看研发的送验材料。\n"+
		"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、验收人、送验版本和结论。\n"+
		"只写这份报告，不改业务代码，不推送、不合并。",
		w.Step.Member.Name, Code(w.ID), w.Round, filepath.Join(handoff, packageOf(w)), filepath.Join(handoff, reportOf(w)))
}

const workSelect = `SELECT t.id,t.team_id,t.module_id,COALESCE(m.name,''),t.title,t.source,t.source_file,t.source_sha,t.version,t.version_kind,t.version_check,
 t.basis,t.round,t.flow,t.deliverables,t.state,t.paused_from,t.reason,t.hold,t.revision,t.created_at,t.updated_at,COALESCE(t.replaces,0),
 s.id,s.kind,s.member_id,s.member,s.round,s.input_version,s.state,COALESCE(a.id,0),COALESCE(a.n,0),COALESCE(a.mode,''),COALESCE(a.state,'')
 FROM team_task t JOIN team_step s ON s.task_id=t.id LEFT JOIN team_module m ON m.id=t.module_id
 LEFT JOIN team_attempt a ON a.id=(SELECT MAX(id) FROM team_attempt WHERE step_id=s.id)`

func scanWork(rows interface{ Scan(...any) error }) (*Work, error) {
	var w Work
	var s Step
	var a Attempt
	var items, snap string
	if err := rows.Scan(&w.ID, &w.TeamID, &w.ModuleID, &w.Module, &w.Title, &w.Source, &w.SourceFile, &w.SourceSHA, &w.Version, &w.VersionKind, &w.VersionCheck,
		&w.Basis, &w.Round, &w.Flow, &items, &w.State, &w.PausedFrom, &w.Reason, &w.Hold, &w.Revision, &w.Created, &w.Updated, &w.Replaces,
		&s.ID, &s.Kind, &s.MemberID, &snap, &s.Round, &s.Input, &s.State, &a.ID, &a.N, &a.Mode, &a.State); err != nil {
		return nil, err
	}
	w.Code = Code(w.ID)
	_ = json.Unmarshal([]byte(items), &w.Deliverables)
	_ = json.Unmarshal([]byte(snap), &s.Member)
	if a.ID != 0 {
		s.Attempt = &a
	}
	w.Step = &s
	return &w, nil
}

func load(ctx context.Context, q querier, id int64) (*Work, error) {
	w, err := scanWork(q.QueryRowContext(ctx, workSelect+" WHERE t.id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Invalid("找不到这个协作任务，请刷新。")
	}
	if err != nil {
		return nil, err
	}
	w.Run, err = lastRun(ctx, q, w.ID)
	return w, err
}

// ListWork lists a team's tasks, newest first.
func ListWork(ctx context.Context, db *sql.DB, teamID int64) ([]Work, error) {
	rows, err := db.QueryContext(ctx, workSelect+" WHERE t.team_id=? ORDER BY t.id DESC", teamID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Work{}
	for rows.Next() {
		w, err := scanWork(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Run, err = lastRun(ctx, db, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

// GetWork is a task with its record, files and the instruction to copy.
func GetWork(ctx context.Context, db *sql.DB, teamID, id int64, handoff string) (*Work, error) {
	w, err := load(ctx, db, id)
	if err != nil {
		return nil, err
	}
	if w.TeamID != teamID {
		return nil, Invalid("找不到这个协作任务，请刷新。")
	}
	rows, err := db.QueryContext(ctx, "SELECT id,kind,text,at FROM team_event WHERE task_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	w.Events = []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Kind, &e.Text, &e.At); err != nil {
			return nil, err
		}
		w.Events = append(w.Events, e)
	}
	rows.Close()
	arts, err := db.QueryContext(ctx, "SELECT id,kind,path,sha256,size,origin,late,at FROM team_artifact WHERE task_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer arts.Close()
	w.Artifacts = []Artifact{}
	for arts.Next() {
		var a Artifact
		if err := arts.Scan(&a.ID, &a.Kind, &a.Path, &a.SHA, &a.Size, &a.Origin, &a.Late, &a.At); err != nil {
			return nil, err
		}
		w.Artifacts = append(w.Artifacts, a)
	}
	w.Handoff = handoff
	if w.Step.Attempt != nil && handoff != "" && w.Step.Attempt.State != "abandoned" {
		w.Package, w.Report = filepath.Join(handoff, packageOf(w)), filepath.Join(handoff, reportOf(w))
		if w.State == "ready" || w.State == "waiting" {
			w.Instruction = instruction(w, handoff)
		}
	}
	return w, arts.Err()
}

// Action is one owner action on a task.
type Action struct {
	Task     int64  `json:"task"`
	Revision int64  `json:"revision"`
	Kind     string `json:"kind"`
	Request  string `json:"request"`
	Text     string `json:"text"`      // a pasted report
	FromFile bool   `json:"from_file"` // read the report from the task folder
}

// verdicts are the only conclusions a report may state, as the whole value.
var verdicts = []string{"通过", "退回", "需要产品决策"}

// bare strips Markdown emphasis and code marks, spaces and closing
// punctuation around a header value. Marks inside it stay: a member named
// qa_lead or a*b is compared as written.
func bare(v string) string {
	for {
		t := strings.Trim(strings.TrimRight(strings.TrimSpace(v), "。.！!；;"), "*`_ \t")
		if t == v {
			return t
		}
		v = t
	}
}

// reportCheck reads the header of a report and lists what does not match.
// The conclusion must be exactly one of verdicts: 「不通过」「通过但需退回」
// and the like are refused, never read as a pass.
func reportCheck(w *Work, text string) (string, []string) {
	c := checkReport(w, text)
	return c.verdict, c.bad
}

// headerCheck is what checkReport found in a report's header.
type headerCheck struct {
	verdict string
	bad     []string // everything that does not match, in words
	// mismatch: a line names another task, step, attempt, member or
	// version than this one (错配): the report is not this attempt's.
	mismatch bool
	// matched counts the lines that name this attempt: the text is a
	// report for it, only its header needs fixing, when there is no
	// mismatch.
	matched int
}

// fixable reports whether only the header's form is wrong (a missing
// line, a conclusion that is not one of verdicts) in what is this
// attempt's report: asking the member to fix the header is enough.
func (c headerCheck) fixable() bool {
	return len(c.bad) > 0 && !c.mismatch && c.matched >= 2
}

func checkReport(w *Work, text string) headerCheck {
	var c headerCheck
	fields := map[string]string{}
	for _, line := range strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n") {
		if m := fieldRE.FindStringSubmatch(line); m != nil {
			k := bare(m[1])
			if _, seen := fields[k]; !seen {
				fields[k] = bare(m[2])
			}
		}
	}
	var bad []string
	want := []struct{ key, value string }{
		{"任务", Code(w.ID)}, {"步骤", fmt.Sprintf("S-%d", w.Step.ID)}, {"尝试", fmt.Sprintf("A-%d", w.Step.Attempt.ID)},
		{"验收人", w.Step.Member.Name}, {"送验版本", w.Version},
	}
	for _, f := range want {
		got := fields[f.key]
		words := strings.Fields(got)
		switch {
		case len(words) == 0:
			bad = append(bad, "缺少「"+f.key+"」")
		case !strings.EqualFold(words[0], bare(f.value)) && !strings.EqualFold(got, bare(f.value)):
			bad = append(bad, "「"+f.key+"」是 "+clip(got, 80)+"，应为 "+f.value)
			c.mismatch = true
		default:
			c.matched++
		}
	}
	for _, v := range verdicts {
		if fields["结论"] == v {
			c.verdict = v
		}
	}
	if c.verdict == "" {
		bad = append(bad, "「结论」只能写「通过」「退回」「需要产品决策」中的一个，不要加别的字")
	}
	c.bad = bad
	return c
}

// Act applies one owner action. A repeated request ID is applied once.
func Act(ctx context.Context, db *sql.DB, env Env, teamID int64, a Action) error {
	if !requestRE.MatchString(a.Request) {
		return Invalid("请求无效，请刷新页面后重试。")
	}
	// A repeated request succeeds without doing anything again, even after
	// the task moved on.
	var seen int64
	if err := db.QueryRowContext(ctx, "SELECT task_id FROM team_event WHERE source_event=?", a.Request).Scan(&seen); err == nil {
		if seen != a.Task {
			return Invalid("请求无效，请刷新页面后重试。")
		}
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	w, err := load(ctx, db, a.Task)
	if err != nil {
		return err
	}
	if w.TeamID != teamID {
		return Invalid("找不到这个协作任务，请刷新。")
	}
	var report []byte
	var reportSum, verdict, pasted string
	if a.Kind == "report" {
		if w.Step.Attempt == nil {
			return Invalid("这个任务还没有生成任务包，没有可以回填的报告。")
		}
		if err := env.Folder(); err != nil {
			return err
		}
		if a.FromFile {
			_, b, sum, err := ReadFile(env.Handoff, reportOf(w))
			if err != nil {
				return Invalid("读不到报告文件 " + reportOf(w) + "：" + err.Error())
			}
			report, reportSum = b, sum
		} else {
			if strings.TrimSpace(a.Text) == "" || len(a.Text) > MaxInput {
				return Invalid("请粘贴报告内容（不超过 512 KB），或改为从任务目录读取。")
			}
			report = []byte(a.Text)
		}
		var bad []string
		verdict, bad = reportCheck(w, string(report))
		if len(bad) > 0 {
			return Invalid("报告和这次交接对不上：" + strings.Join(bad, "；") + "。请改好报告开头再回填。")
		}
		if !a.FromFile && w.State != "cancelled" {
			if w.State != "waiting" && w.State != "ready" && w.State != "unclear" {
				return stateErr(w.State)
			}
			// A report already in the task folder with other content (the
			// member's own, header wrong) stays as it is: the pasted one is
			// kept next to it.
			pasted = reportOf(w)
			if _, old, _, err := ReadFile(env.Handoff, pasted); err == nil && digest(old) != digest(report) {
				pasted = manualReportOf(w)
			}
			sum, _, err := Publish(env.Handoff, pasted, report)
			if err != nil {
				return Invalid("报告写不进任务目录：" + err.Error())
			}
			reportSum = sum
		}
		if reportSum == "" {
			reportSum = digest(report)
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// Again under the write lock: a concurrent copy of this request.
	if err := tx.QueryRowContext(ctx, "SELECT task_id FROM team_event WHERE source_event=?", a.Request).Scan(&seen); err == nil {
		return nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	now := env.now()
	step, attempt := w.Step.ID, int64(0)
	if w.Step.Attempt != nil {
		attempt = w.Step.Attempt.ID
	}
	// move changes the state at the expected revision.
	move := func(from []string, to, reason string) error {
		if !contains(from, w.State) {
			return stateErr(w.State)
		}
		r, err := tx.ExecContext(ctx, "UPDATE team_task SET state=?,reason=?,revision=revision+1,updated_at=? WHERE id=? AND revision=? AND state=?", to, reason, now, w.ID, a.Revision, w.State)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return Conflict
		}
		return nil
	}
	stillMember := func() (string, error) {
		m, err := memberIn(ctx, tx, w.TeamID, w.ModuleID, w.Step.MemberID)
		if err != nil {
			return "", err
		}
		if d := drift(w.Step.Member, m); d != "" {
			return d, nil
		}
		if env.Member != nil {
			return env.Member(ctx, *m), nil
		}
		return "", nil
	}
	again := false // publish again after the commit
	var text, kind = "", a.Kind
	switch a.Kind {
	case "copy":
		if w.State != "ready" && w.State != "waiting" {
			return stateErr(w.State)
		}
		text = "复制了交接指令。复制不算派发，任务还要在 IDE 里由你开始。"
	case "confirm", "recheck":
		from := map[string]string{"confirm": "draft", "recheck": "review"}[a.Kind]
		if err := move([]string{from}, "review", ""); err != nil {
			return err
		}
		if a.Kind == "confirm" {
			if err := newAttempt(ctx, tx, w.ID, step, now); err != nil {
				return err
			}
			text = "确认草稿，开始核对。"
		} else {
			text = "重新核对。"
		}
		again = true
	case "start":
		d, err := stillMember()
		if err != nil {
			return err
		}
		if d != "" {
			if !contains([]string{"ready"}, w.State) {
				return stateErr(w.State)
			}
			if err := pause(ctx, tx, w.ID, d, now); err != nil {
				return err
			}
			kind, text = "start_refused", "没有记为开始："+d
			break
		}
		if err := move([]string{"ready"}, "waiting", ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='started' WHERE id=? AND state='prepared'", attempt); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_report' WHERE id=?", step); err != nil {
			return err
		}
		text = "你标记已在 IDE 里开始（手动）。AgentRelay 不控制这次执行，也无法强制控制用量；等待报告。"
	case "dispatch":
		// 再试一次: the runner tries this task again (setup wakes it).
		if err := move([]string{"ready"}, "ready", ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET hold=0 WHERE id=?", w.ID); err != nil {
			return err
		}
		text = "你让 AgentRelay 再试一次自动开始。"
	case "stop":
		if w.State != "running" {
			return stateErr(w.State)
		}
		r, err := tx.ExecContext(ctx, "UPDATE team_run SET stop_now=1 WHERE task_id=? AND state IN ('recorded','sent')", w.ID)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 0 {
			return stateErr(w.State)
		}
		text = "你停止了这次执行，AgentRelay 正在中断它。已做的改动留在原处。"
	case "retry":
		if err := move([]string{"ready", "waiting", "unclear"}, "review", ""); err != nil {
			return err
		}
		if err := newAttempt(ctx, tx, w.ID, step, now); err != nil {
			return err
		}
		text = "换一次尝试：原尝试 A-" + fmt.Sprint(attempt) + " 作废，它之后送回的报告不再计入。"
		again = true
	case "pause":
		if w.State == "running" {
			// The turn under way ends first; RunEnded then pauses.
			r, err := tx.ExecContext(ctx, "UPDATE team_run SET pause_after=1 WHERE task_id=? AND state IN ('recorded','sent') AND pause_after=0", w.ID)
			if err != nil {
				return err
			}
			if n, _ := r.RowsAffected(); n == 0 {
				return Invalid("已经要求这一轮做完后暂停了。要立即停下，请点「停止」。")
			}
			text = "你要求暂停：这一轮做完后停下，不再开始新的工作。要立即停下，请点「停止」。"
			break
		}
		if !contains([]string{"review", "ready", "waiting"}, w.State) {
			return stateErr(w.State)
		}
		r, err := tx.ExecContext(ctx, "UPDATE team_task SET paused_from=state,state='paused',reason=?,hold=0,revision=revision+1,updated_at=? WHERE id=? AND revision=?", "你暂停了这个任务。", now, w.ID, a.Revision)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return Conflict
		}
		text = "你暂停了任务，不再自动开始，也不生成新的交接。"
		if w.State == "waiting" && (w.Run == nil || w.Run.Attempt != attempt) {
			text += "IDE 里手动开始的工作 AgentRelay 停不了，请你自己停下或接管。"
		}
	case "resume":
		if w.State != "paused" {
			return stateErr(w.State)
		}
		d, err := stillMember()
		if err != nil {
			return err
		}
		if err == nil && d == "" {
			if e := env.Folder(); e != nil {
				d = e.Error()
			}
		}
		if d != "" {
			return Invalid("还不能恢复：" + d)
		}
		to := w.PausedFrom
		if to == "ready" || to == "review" || to == "" {
			to, again = "review", true
		}
		r, err := tx.ExecContext(ctx, "UPDATE team_task SET state=?,paused_from='',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND revision=? AND state='paused'", to, now, w.ID, a.Revision)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			return Conflict
		}
		text = "恢复任务，已重新核对验收成员和交接目录。"
	case "cancel":
		if err := move([]string{"draft", "review", "ready", "running", "waiting", "unclear", "paused", "pending"}, "cancelled", ""); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_run SET stop_now=1 WHERE task_id=? AND state IN ('recorded','sent')", w.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='abandoned' WHERE step_id=? AND state IN ('prepared','started')", step); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='stopped' WHERE id=? AND state<>'reported'", step); err != nil {
			return err
		}
		text = "你取消了任务。之后送回的结果只记入历史。"
		if w.State == "running" {
			text = "你取消了任务，AgentRelay 正在中断这次执行。之后送回的结果只记入历史。"
		}
	case "close":
		if err := move([]string{"pending"}, "closed", ""); err != nil {
			return err
		}
		text = "你处理完了验收结论，任务结束。"
	case "report":
		late := w.State == "cancelled" || w.Step.Attempt.State == "abandoned"
		if !late {
			if err := move([]string{"waiting", "ready", "unclear"}, "pending", "验收结论："+verdict+"（手动回填，只供你核对）"); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='reported' WHERE id=?", attempt); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='reported' WHERE id=?", step); err != nil {
				return err
			}
			text = "收到手动回填的验收报告，结论「" + verdict + "」，已核对任务、步骤、尝试、验收人和版本。没有可信的执行证据，只供你核对，不会触发任何授权。"
		} else {
			kind = "late_report"
			text = "任务已取消，迟到的报告（结论「" + verdict + "」）只记入历史。"
		}
		path := reportOf(w)
		if pasted != "" {
			path = pasted
		}
		if !a.FromFile && late {
			path = "（粘贴的内容，没有写入任务目录）"
		}
		if pasted == manualReportOf(w) {
			text += "任务目录里已有一份不同的报告，原文件没动，粘贴的内容另存为 " + pasted + "。"
		}
		if err := artifact(ctx, tx, w.ID, step, attempt, "report", path, reportSum, int64(len(report)), "manual", late, now); err != nil {
			return err
		}
	default:
		return Invalid("无法识别这项操作。")
	}
	if err := event(ctx, tx, w.ID, step, attempt, kind, a.Request, text, now); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	if again {
		prepare(ctx, db, env, w.ID)
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

var stateNames = map[string]string{"draft": "草稿", "review": "待核对", "ready": "自动开始", "running": "执行中", "waiting": "等待报告",
	"unclear": "待核对", "pending": "待处理", "paused": "已暂停", "cancelled": "已取消", "closed": "已结束"}

func stateErr(state string) error {
	return Invalid("任务现在是「" + stateNames[state] + "」，不能做这一步。请刷新后再试。")
}

// activeWork names an active task holding the rows matched by where, ""
// when none. Used before removing a member, a module or a team.
func activeWork(ctx context.Context, tx *sql.Tx, where string, arg int64) (string, error) {
	var id int64
	err := tx.QueryRowContext(ctx, `SELECT t.id FROM team_task t JOIN team_step s ON s.task_id=t.id WHERE t.state IN `+activeSQL+` AND `+where+` ORDER BY t.id LIMIT 1`, arg).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return Code(id), nil
}

// pauseForMember pauses the active tasks of a member whose role, tool,
// session, model or effort changed, in the save's transaction.
func pauseForMember(ctx context.Context, tx *sql.Tx, m Member, now int64) error {
	rows, err := tx.QueryContext(ctx, `SELECT t.id,s.member FROM team_task t JOIN team_step s ON s.task_id=t.id WHERE s.member_id=? AND t.state IN ('review','ready','waiting')`, m.ID)
	if err != nil {
		return err
	}
	var hit []struct {
		id     int64
		reason string
	}
	for rows.Next() {
		var id int64
		var snap string
		var s Member
		if err := rows.Scan(&id, &snap); err != nil {
			rows.Close()
			return err
		}
		_ = json.Unmarshal([]byte(snap), &s)
		if d := drift(s, &m); d != "" {
			hit = append(hit, struct {
				id     int64
				reason string
			}{id, d})
		}
	}
	rows.Close()
	for _, h := range hit {
		if err := pause(ctx, tx, h.id, h.reason, now); err != nil {
			return err
		}
	}
	return nil
}
