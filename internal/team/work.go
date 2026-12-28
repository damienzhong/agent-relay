package team

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

// FlowAcceptance is the version of the flow this code runs. Flow 2
// (P2.3.1) asks the report for a table of checks and their evidence; a
// task of flow 1 keeps its package as it was.
const FlowAcceptance = 2

// dedupeFlow is the flow in the identity of an acceptance (Dedupe): still
// 1, so a note sent before flow 2 is still found when it is sent again.
const dedupeFlow = 1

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
	// SourceKind: note (an imported handoff note) or commit (a local commit
	// the owner picked, P2.3.1). Goal is what the owner wants checked;
	// Branch and CommitAt describe the commit.
	SourceKind string `json:"source_kind"`
	// NeedFlow is the flow a need goes through (feature, small, fix,
	// solo); "feature" for everything else.
	NeedFlow string `json:"need_flow"`
	Goal     string `json:"goal"`
	Branch   string `json:"branch"`
	CommitAt int64  `json:"commit_at"`
	// Mode is how the task's attempts are carried: auto (AgentRelay
	// dispatches them) or manual (the owner starts them in the IDE).
	Mode       string `json:"mode"`
	State      string `json:"state"`
	PausedFrom string `json:"paused_from"`
	Reason     string `json:"reason"`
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
	// Snapshot is the exported copy of the commit the reviewer works in
	// (a commit task, once it is exported).
	Snapshot string `json:"snapshot,omitempty"`
	// Evidence is the report's checks and their evidence (a detail; in the
	// list only the counts, of a pending task).
	Evidence *Evidence `json:"evidence,omitempty"`
	// A need: Label is its state as the console names it (等你审核, 研发中…);
	// in a detail its design versions (oldest first), what the developer
	// left in the isolated copy, and for a design waiting for the owner
	// the developer an approval goes to and why it could not start.
	Label    string    `json:"label,omitempty"`
	Designs  []Design  `json:"designs,omitempty"`
	Delivery *Delivery `json:"delivery,omitempty"`
	// Delivered (v27 17a) is what the current step handed in, as the page
	// opens on it: code (a change), read (a read-only answer: a research
	// report, or a version that changed no file) or design. "" before.
	Delivered string `json:"delivered,omitempty"`
	// Ask is the open ask of a read-only answer (its ways to go on, 要你定;
	// 0 when none). Took is who did the current step: when and the
	// credits it used.
	Ask int64 `json:"ask,omitempty"`
	// Asked is that ask as it is now (also once chosen: its options and
	// the owner's choice, -1 none), for the task's conversation.
	Asked *BNote `json:"asked,omitempty"`
	Took  *Took  `json:"took,omitempty"`
	// prodDigest is the recorded digest of the current develop step's
	// product ("" when none).
	prodDigest  string
	Next        *Member `json:"next,omitempty"`
	NextProblem string  `json:"next_problem,omitempty"`
	// Products are a need's product versions (P2.3.3, oldest first);
	// Tester is the module's tester a passed experience goes to.
	Products []Product `json:"products,omitempty"`
	// Assessment is the test loop of the latest product version (P2.3.4):
	// the checks, problems, rounds and the one recommendation.
	Assessment *Assessment `json:"assessment,omitempty"`
	// Releases are the need's release plans (P3, newest first);
	// ReleaseProblem why 准备发布 is not possible now ("" when it is);
	// ReleaseEnvs the environments it may go to.
	Releases       []Release    `json:"releases,omitempty"`
	ReleaseProblem string       `json:"release_problem,omitempty"`
	ReleaseEnvs    []ReleaseEnv `json:"release_envs,omitempty"`
	// ReleaseVoid: why the newest plan is void (expired or changed; ""
	// when it is not), for the list's 下一步.
	ReleaseVoid string  `json:"release_void,omitempty"`
	Tester      *Member `json:"tester,omitempty"`
	// Graph is a need's 任务图 (detail only).
	Graph *TaskGraph `json:"graph,omitempty"`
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
	// Marked is when the owner marked this attempt started in the IDE
	// (我已在 IDE 开始; detail only): AgentRelay cannot know when a
	// hand-carried attempt really started.
	Marked int64 `json:"marked,omitempty"`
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
	// Export writes the files of commit, a full commit of the project, as
	// a tar stream (git archive); nil when the project has no git.
	Export func(ctx context.Context, commit string, w io.Writer) error
	// Head is the project's current full commit (a need's isolated copy
	// for the developer is exported from it); nil when there is no git.
	Head func(ctx context.Context) (string, error)
	// Heads are the project's newest local branch heads (full commits),
	// newest first: where a release finds the accepted version by itself
	// (发布前要我看 关着); nil when there is no git.
	Heads func(ctx context.Context, n int) ([]string, error)
	// Phone is the owner's verified private chat a 重新发送原件 tap may send
	// to, confirmed for that tap; nil (PhoneWhy says why) sends nothing.
	Phone    *Recipient
	PhoneWhy string
	// Isolation says why the executor of member's tool cannot be trusted
	// to keep a fix to its copy (its write isolation was not verified by a
	// real run); "" when it can. Nil: never verified, so no automatic fix
	// is dispatched (交研发处理).
	Isolation func(ctx context.Context, m Member) string
	// ReleaseTimeout bounds one call of the release program (0: the
	// defaults, 2 minutes and 15 for a verification).
	ReleaseTimeout time.Duration
	// Post posts a phone card (a release's confirm card after 查看发布计划);
	// nil posts nothing.
	Post func(ctx context.Context, c Card)
	// Quota is the month's Kiro credits (used, limit; limit 0: unknown),
	// for 额度多约 X% of a change to a need; nil: unknown.
	Quota func() (used, limit float64)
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
	// Manual: the owner starts it in the IDE (only an instruction to copy).
	Manual bool `json:"manual"`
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
	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%d\x00%s\x00%s\x00%s\x00%d\x00%d", teamID, moduleID, norm(source), strings.ToLower(version), norm(basis), round, dedupeFlow)))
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
	who := map[string]string{"product": "产品成员", "dev": "研发成员", "research": "调研成员"}[snap.Role]
	if who == "" {
		who = "验收成员"
	}
	role := snap.Role
	if role == "" {
		role = "qa"
	}
	switch {
	case now == nil:
		return who + "已被移除。"
	case now.Role != role && role == "qa":
		return "验收成员的角色改了，不再是独立验收。"
	case now.Role != role:
		return who + "的角色改了。"
	case now.Tool != snap.Tool:
		return who + "换了 AI 工具。"
	case now.Session != snap.Session:
		return who + "的会话绑定改了。"
	case now.Model != snap.Model || now.Effort != snap.Effort:
		return who + "的模型或思考强度改了。"
	}
	return ""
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
	// Since P2.2 a new attempt is dispatched by AgentRelay ('auto'), unless
	// the task is carried by hand (P2.3.1: the owner starts it in the IDE;
	// P2.1's tasks were all manual).
	// A team that wants the work seen in the IDE turns the task manual.
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET mode='manual' WHERE id=? AND (SELECT ide_visible FROM ai_team a WHERE a.id=team_task.team_id)=1", task); err != nil {
		return err
	}
	var mode string
	if err := tx.QueryRowContext(ctx, "SELECT mode FROM team_task WHERE id=?", task).Scan(&mode); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_attempt(step_id,n,mode,state,created_at) VALUES(?,?,?,'prepared',?)", step, n, mode, now); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_start' WHERE id=?", step)
	return err
}

// paths of a task's files, relative to the handoff folder.
func dirOf(w *Work) string {
	if w.SourceKind == "need" && w.Step != nil {
		return needDir(w)
	}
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
	if p := memberCheck(ctx, db, env, w.ID, *cur); p != "" {
		fail(p, true)
		return
	}
	// The source snapshot pins what the reviewer reads: from the original
	// note the first time (it must still be the previewed content), from
	// the snapshot afterwards.
	var src []byte
	srcSum := w.SourceSHA
	if w.SourceKind == "need" {
		// AgentRelay writes it from the need, the decisions and (for the
		// developer) the approved version only.
		text, err := needSource(ctx, db, w, env.Handoff)
		if err != nil {
			var bad Invalid
			if errors.As(err, &bad) {
				fail(string(bad), false)
			}
			return
		}
		src = []byte(text)
		srcSum = digest(src)
	} else if _, b, sum, err := ReadFile(env.Handoff, sourceOf(w)); err == nil && sum == w.SourceSHA {
		src = b
	} else if w.SourceKind == "commit" {
		// AgentRelay wrote it from the task's own fields.
		materials, err := materialsOf(ctx, db, id)
		if err != nil {
			return
		}
		src = []byte(commitSource(w, materials))
		if digest(src) != w.SourceSHA {
			fail("验收材料和创建任务时不一样了，请取消这个任务后重新新建。", false)
			return
		}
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
	if w.SourceKind == "need" && (w.Step.Kind == StepFix || w.Step.Kind == StepRecheck) {
		// The fix works in a copy of the tested version, the recheck in a
		// copy of the version it rechecks; nothing earlier is written.
		rel, err := loopCopy(ctx, env, db, w)
		if err != nil {
			var bad Invalid
			if errors.As(err, &bad) {
				fail(string(bad), false)
			}
			return
		}
		w.Snapshot = filepath.Join(env.Handoff, rel)
	} else if w.SourceKind == "need" && w.Step.Kind == StepTest {
		// The tester works in a copy of exactly the version the owner
		// passed (the developer's copy as delivered), never the project's
		// HEAD.
		rel, err := testCopy(ctx, env, db, w)
		if err != nil {
			var bad Invalid
			if errors.As(err, &bad) {
				fail(string(bad), false)
			}
			return
		}
		w.Snapshot = filepath.Join(env.Handoff, rel)
	} else if w.SourceKind == "commit" || w.SourceKind == "need" && w.Step.Kind == StepDevelop {
		// The reviewer works in an exported copy of the commit, never in
		// the project's work tree (which may hold uncommitted changes);
		// so does a need's developer, in a copy of the project's commit
		// when the design was approved.
		rel, err := exportSnapshot(ctx, env, w)
		if err != nil {
			fail(err.Error(), false)
			return
		}
		w.Snapshot = filepath.Join(env.Handoff, rel)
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
	origin := "imported"
	if w.SourceKind == "commit" || w.SourceKind == "need" {
		origin = "generated"
	}
	srcStep := int64(0)
	if w.SourceKind == "need" {
		srcStep = w.Step.ID
	}
	if err := artifact(ctx, tx, id, srcStep, 0, "source", sourceOf(w), srcSum, int64(len(src)), origin, false, t); err != nil {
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
	if w.SourceKind == "need" {
		what, who := fmt.Sprintf("设计任务包（第 %d 版，尝试 A-%d）", w.Step.Round, w.Step.Attempt.ID), "产品成员"
		switch w.Step.Kind {
		case StepDevelop:
			v, _ := devBase(w.Step)
			what, who = fmt.Sprintf("研发任务包（设计第 %d 版，尝试 A-%d）和独立副本", v, w.Step.Attempt.ID), "研发成员"
			if from := devFrom(w.Step); from > 0 {
				with := "带你的反馈"
				var kind string
				_ = tx.QueryRowContext(ctx, `SELECT d.kind FROM team_decision d JOIN team_step s ON s.id=d.step_id WHERE s.task_id=? AND s.kind='develop' AND s.round=?`, w.ID, from).Scan(&kind)
				if kind == "approve" {
					with = "带测试发现的问题"
				}
				what = fmt.Sprintf("研发任务包（成品第 %d 版，%s，尝试 A-%d）和接着第 %d 版的独立副本", w.Step.Round, with, w.Step.Attempt.ID, from)
			}
		case StepTest:
			n, sum := testOf(w.Step)
			what, who = fmt.Sprintf("测试任务包（成品第 %d 版，摘要 %s，尝试 A-%d）和测试副本", n, short(sum), w.Step.Attempt.ID), "质量成员"
		case StepFix:
			what, who = fmt.Sprintf("第 %d 轮修复任务包（尝试 A-%d）和本轮修复副本", w.Step.Round, w.Step.Attempt.ID), "质量成员"
		case StepRecheck:
			_, sum := stepFrom(w.Step)
			what, who = fmt.Sprintf("复验任务包（版本 %s，尝试 A-%d）和复验副本", short(sum), w.Step.Attempt.ID), "质量成员"
		}
		text = "已生成" + what + "。自动开始：" + who + "的工具连上、会话空闲时，AgentRelay 在成员的会话里开始。"
		if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
			text = "已生成" + what + "。自动开始：" + who + "的工具连上时，AgentRelay 在一个新的独立会话里开始（不用原验收会话，也不用研发会话）。"
		}
		if w.Step.Attempt.Mode == "manual" {
			text = "已生成" + what + "。这是手动交接：复制交接指令发给" + who + "，复制不算派发，AgentRelay 不在后台启动会话。"
		}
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
	if w.SourceKind == "commit" {
		return "本地提交，只核对本地版本，远端没有核对"
	}
	if w.VersionKind == "digest" {
		return "送验单内容摘要，没有提交号"
	}
	if w.VersionCheck == "local" {
		return "本地仓库已找到这个提交，远端版本待核对"
	}
	return "版本待核对"
}

func toolName(t string) string {
	return map[string]string{"kiro": "Kiro", "codex": "Codex", "claude": "Claude Code", "custom": "你加的模型"}[t]
}

// ModelText is the member's model and effort as the cards and records say
// them: 「默认模型」, 「opus · high」; for a custom model 「沿用 名字 的设置」
// or 「强度 high」 (ModelText).
func (a Member) ModelText() string { return ModelText(a.Tool, a.Model, a.Effort) }

func memberLine(a Member) string {
	session := "专属会话"
	if a.Session != "" {
		session = "会话 " + a.Session
	}
	return Assistant(a.Tool, a.Model) + " · " + a.ModelText() + " · " + session
}

// packageText is the acceptance package. project (an AgentRelay attempt)
// is where the reviewer works, written into the package.
func packageText(w *Work, handoff, project string) string {
	if w.SourceKind == "need" {
		return needPackage(w, handoff, project)
	}
	a := w.Step.Member
	var b strings.Builder
	p := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	auto := w.Step.Attempt.Mode != "manual"
	commit := w.SourceKind == "commit"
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
	if (auto || commit) && project != "" {
		p("- 项目：%s", project)
	}
	p("- 送验版本：%s（%s）", w.Version, versionNote(w))
	if commit && w.Snapshot != "" {
		p("- 版本副本：%s（AgentRelay 从这个提交导出，只有这个提交里的文件；工作区里没有提交的改动不在里面）", w.Snapshot)
	}
	if !commit {
		p("- 验收依据：%s", w.Basis)
	}
	p("- 流程版本：%d", w.Flow)
	p("")
	if commit {
		p("## 验收目标")
		p("")
		p("用户写的，原样照录：")
		p("")
		for _, l := range strings.Split(w.Goal, "\n") {
			p("> %s", strings.TrimRight(l, " \t"))
		}
		p("")
	}
	p("## 交付物")
	p("")
	for _, d := range w.Deliverables {
		p("- %s", d)
	}
	p("")
	p("## 顺序")
	p("")
	switch {
	case commit:
		p("1. 先读上面的验收目标，写下检查清单，每一项都会写进报告的「检查项与证据」。")
		p("2. 清单写好后，再看验收材料：%s", filepath.Join(handoff, sourceOf(w)))
		p("3. 在版本副本里逐项核对，能实际运行的就实际运行（实测），记录做了什么、看到了什么；做不到的写明缺什么。")
	default:
		p("1. 先读验收依据（%s），写下检查清单。", w.Basis)
		p("2. 清单写好后，再看研发的送验材料：%s", filepath.Join(handoff, sourceOf(w)))
		p("3. 逐项核对送验版本 %s 是否满足清单，记录问题和复现步骤。", w.Version)
	}
	p("")
	p("## 权限")
	p("")
	switch {
	case commit && w.Snapshot != "":
		p("- 只在版本副本 %s 里读代码、跑命令。项目 %s 的工作区可能有没提交的改动，不在这次范围：不要在那里跑命令、改文件或切换分支。", w.Snapshot, project)
	case auto && project != "":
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
	if w.Flow >= 2 {
		p("")
		b.WriteString(evidenceFormat)
	}
	return b.String()
}

// evidenceFormat asks a report of flow 2 for its checks, one row each, so
// what was run, simulated, failed or not verified is told apart.
const evidenceFormat = "开头几行之后，写一节「检查项与证据」，一项检查一行：\n\n" +
	"```\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 一项检查 | 实测通过 | 做了什么、看到了什么 |\n```\n\n" +
	"「结果」只写这几个词之一：实测通过（真的运行过，看到了结果）、模拟通过（只读代码、跑替身或模拟数据）、失败（实际结果不对）、未验证（没条件做，写明缺什么）。" +
	"做的过程中可以先写「执行中」「待执行」，做完改成上面四个之一。没有实际运行过的不要写「实测通过」。\n"

// headerFormat is the 报告格式 section's text: the header lines a report
// starts with, as the package and the request to fix them give it.
func headerFormat(w *Work) string {
	if w.SourceKind == "need" {
		return needHeaderFormat(w)
	}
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
	if w.SourceKind == "need" {
		return needPrompt(w, handoff, project, m)
	}
	var b strings.Builder
	fmt.Fprintf(&b, "这是 AgentRelay 自动派发的协作任务 %s（AI 团队「独立验收」步骤），不是用户在 IDE 里发的消息。\n", Code(w.ID))
	switch {
	case w.SourceKind == "commit" && w.Snapshot != "":
		fmt.Fprintf(&b, "版本副本：%s（这次要验收的提交，AgentRelay 已经导出好）。先 cd 到版本副本里，在那里读代码、跑命令。项目 %s 的工作区可能有没提交的改动，不在这次范围：不要在那里跑命令、改文件或切换分支。\n", w.Snapshot, project)
	case project != "":
		fmt.Fprintf(&b, "项目：%s。只在这个项目里工作：先 cd 到项目里再跑命令，不读、不改项目以外的文件（交接目录里的任务包和送验材料除外）。\n", project)
	}
	if r := strings.TrimSpace(m.Prompt); r != "" {
		fmt.Fprintf(&b, "\n你的角色（%s）：\n%s\n\n", m.Name, r)
	}
	b.WriteString(instruction(w, handoff))
	b.WriteString("\n写不进报告文件时，把报告全文作为这一轮的最后回复。做完就结束这一轮，不要等用户回复。")
	return b.String()
}

func instruction(w *Work, handoff string) string {
	if w.SourceKind == "need" {
		return needInstruction(w, handoff)
	}
	if w.Flow >= 2 {
		read := "先读验收依据、写检查清单，再看研发的送验材料。"
		if w.SourceKind == "commit" {
			read = "先读任务包里的验收目标、写检查清单，再在版本副本里逐项核对。"
		}
		return fmt.Sprintf("请以独立验收成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 第 %d 轮的独立验收。\n"+
			"先读任务包：%s\n%s\n"+
			"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、验收人、送验版本和结论，再写「检查项与证据」，每一项写明实测通过、模拟通过、失败或未验证。\n"+
			"只写这份报告，不改业务代码，不推送、不合并。",
			w.Step.Member.Name, Code(w.ID), w.Round, filepath.Join(handoff, packageOf(w)), read, filepath.Join(handoff, reportOf(w)))
	}
	return fmt.Sprintf("请以独立验收成员「%s」的身份，在这个会话里完成 AgentRelay 协作任务 %s 第 %d 轮的独立验收。\n"+
		"先读任务包：%s\n先读验收依据、写检查清单，再看研发的送验材料。\n"+
		"报告写到：%s，开头按任务包里的格式填写任务、步骤、尝试、验收人、送验版本和结论。\n"+
		"只写这份报告，不改业务代码，不推送、不合并。",
		w.Step.Member.Name, Code(w.ID), w.Round, filepath.Join(handoff, packageOf(w)), filepath.Join(handoff, reportOf(w)))
}

const workSelect = `SELECT t.id,t.team_id,t.module_id,COALESCE(m.name,''),t.title,t.source,t.source_file,t.source_sha,t.version,t.version_kind,t.version_check,
 t.basis,t.round,t.flow,t.deliverables,t.source_kind,t.need_flow,t.goal,t.branch,t.commit_at,t.mode,t.state,t.paused_from,t.reason,t.hold,t.revision,t.created_at,t.updated_at,COALESCE(t.replaces,0),
 s.id,s.kind,s.member_id,s.member,s.round,s.input_version,s.state,COALESCE(a.id,0),COALESCE(a.n,0),COALESCE(a.mode,''),COALESCE(a.state,''),
 COALESCE((SELECT p.digest FROM team_product p WHERE p.step_id=s.id),'')
 FROM team_task t JOIN team_step s ON s.id=(SELECT MAX(id) FROM team_step WHERE task_id=t.id) LEFT JOIN team_module m ON m.id=t.module_id
 LEFT JOIN team_attempt a ON a.id=(SELECT MAX(id) FROM team_attempt WHERE step_id=s.id)`

func scanWork(rows interface{ Scan(...any) error }) (*Work, error) {
	var w Work
	var s Step
	var a Attempt
	var items, snap string
	if err := rows.Scan(&w.ID, &w.TeamID, &w.ModuleID, &w.Module, &w.Title, &w.Source, &w.SourceFile, &w.SourceSHA, &w.Version, &w.VersionKind, &w.VersionCheck,
		&w.Basis, &w.Round, &w.Flow, &items, &w.SourceKind, &w.NeedFlow, &w.Goal, &w.Branch, &w.CommitAt, &w.Mode, &w.State, &w.PausedFrom, &w.Reason, &w.Hold, &w.Revision, &w.Created, &w.Updated, &w.Replaces,
		&s.ID, &s.Kind, &s.MemberID, &snap, &s.Round, &s.Input, &s.State, &a.ID, &a.N, &a.Mode, &a.State, &w.prodDigest); err != nil {
		return nil, err
	}
	w.Code = Code(w.ID)
	_ = json.Unmarshal([]byte(items), &w.Deliverables)
	_ = json.Unmarshal([]byte(snap), &s.Member)
	if a.ID != 0 {
		s.Attempt = &a
	}
	w.Step = &s
	if w.SourceKind == "need" {
		w.Label = needStateName(&w)
		w.Delivered = deliveredKind(&w)
	}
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

// ListWork lists a team's tasks, newest first. A task waiting for the
// owner (pending) carries the counts of its evidence read from handoff,
// without the report's text or rows, so the list says what the detail
// says (a failure, a gap, 需要产品决策) and never the report's own
// conclusion alone; without handoff it carries none.
func ListWork(ctx context.Context, db *sql.DB, teamID int64, handoff string) ([]Work, error) {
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
		w := &out[i]
		if w.Run, err = lastRun(ctx, db, w.ID); err != nil {
			return nil, err
		}
		if w.SourceKind == "need" && w.Step != nil && (checkKind(w.Step.Kind) || w.Step.Kind == StepFix) && handoff != "" {
			if err := assessInto(ctx, db, w, handoff); err != nil {
				return nil, err
			}
			if a := w.Assessment; a != nil {
				w.Assessment = &Assessment{Verdict: a.Verdict, Label: a.Label, Head: a.Head}
			}
			if err := releaseLabelInto(ctx, db, w); err != nil {
				return nil, err
			}
		}
		if w.State != "pending" {
			continue
		}
		if w.Evidence, err = evidenceOf(ctx, db, w, handoff); err != nil {
			return nil, err
		}
		if e := w.Evidence; e != nil {
			e.Checks, e.Text, e.Path = []Check{}, "", ""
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
	if w.Step != nil && w.Step.Attempt != nil {
		a := w.Step.Attempt
		err := db.QueryRowContext(ctx, "SELECT at FROM team_event WHERE task_id=? AND attempt_id=? AND kind='start' ORDER BY id DESC LIMIT 1", id, a.ID).Scan(&a.Marked)
		if err != nil && err != sql.ErrNoRows {
			return nil, err
		}
	}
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
	if rel, ok := snapshotOf(handoff, w); ok {
		w.Snapshot = filepath.Join(handoff, rel)
	}
	if w.Evidence, err = evidenceOf(ctx, db, w, handoff); err != nil {
		return nil, err
	}
	if w.SourceKind == "need" {
		if w.Designs, err = designsOf(ctx, db, w, handoff); err != nil {
			return nil, err
		}
		w.Delivery = deliveryOf(handoff, w)
		if err := keepReadOnly(ctx, db, w); err != nil {
			return nil, err
		}
		if w.Products, err = productsOf(ctx, db, w, handoff); err != nil {
			return nil, err
		}
		if err := assessInto(ctx, db, w, handoff); err != nil {
			return nil, err
		}
		if w.Delivered == "read" {
			if n, err := ReadAsk(ctx, db, w, w.Products); err != nil {
				return nil, err
			} else if n != nil && n.State == "open" {
				w.Ask = n.ID
			}
			if n, err := scanNote(db.QueryRowContext(ctx, "SELECT "+noteCols+" FROM butler_note WHERE key=?", readKey(w.ID, w.Step.ID))); err == nil {
				w.Asked = &n
			} else if !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		if w.Took, err = tookOf(ctx, db, w.Step.ID); err != nil {
			return nil, err
		}
		if w.Releases, err = ReleasesOf(ctx, db, w.ID); err != nil {
			return nil, err
		}
		labelByRelease(w, w.Releases)
		if w.Graph, err = GraphOf(ctx, db, w); err != nil {
			return nil, err
		}
		if w.Assessment != nil && w.Assessment.Verdict == "release" || len(w.Releases) > 0 {
			w.ReleaseProblem = ReleaseReady(ctx, db, w, w.Assessment)
			if c, err := ReleaseConfigOf(ctx, db, w.TeamID); err == nil && c != nil {
				w.ReleaseEnvs = c.Envs
			}
		}
		if w.Step.Kind == StepDevelop && w.State != "cancelled" && w.State != "closed" {
			if w.Tester, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "qa"); err != nil {
				return nil, err
			}
			if w.Next, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "dev"); err != nil {
				return nil, err
			}
		}
		if w.Step.Kind == StepDesign && w.State != "cancelled" && w.State != "closed" {
			if w.Next, err = memberOfRole(ctx, db, w.TeamID, w.ModuleID, "dev"); err != nil {
				return nil, err
			}
			if w.Next == nil {
				w.NextProblem = "这个模块还没有研发成员。"
			}
		}
	}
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
	// Checks are what the owner hands in by hand (evidence, 安排补验).
	Checks []ManualCheck `json:"checks,omitempty"`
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
	// content: what is wrong is in the body (a need's design), not only
	// the header's form.
	content bool
}

// fixable reports whether only the header's form is wrong (a missing
// line, a conclusion that is not one of verdicts) in what is this
// attempt's report: asking the member to fix the header is enough.
func (c headerCheck) fixable() bool {
	return len(c.bad) > 0 && !c.mismatch && !c.content && c.matched >= 2
}

func checkReport(w *Work, text string) headerCheck {
	if w.SourceKind == "need" {
		return checkNeedReport(w, text)
	}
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
	var screens []Screen
	var prod productRec
	if a.Kind == "report" {
		screens = designRecords(env, w, string(report))
		prod = productRecord(env, w, string(report))
		w.prodDigest = prod.digest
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
		return memberCheck(ctx, tx, env, w.ID, *m), nil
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
	case "continue":
		// 让研发继续做: the developer said the round is unfinished, so the next
		// round starts from the same approved design in a new copy. The
		// unfinished round's copy and report stay where they are.
		if w.SourceKind != "need" || w.Step.Kind != StepDevelop || w.Step.State != "reported" || !strings.HasPrefix(w.Reason, "研发交付说明：未完成") {
			return Invalid("只有研发说没做完的需求，才能让研发继续做。")
		}
		dev, err := memberOfRole(ctx, tx, w.TeamID, w.ModuleID, "dev")
		if err != nil {
			return err
		}
		if dev == nil {
			return Invalid("这个模块没有研发成员了，没法继续做。请先在「成员与会话」里添加研发成员。")
		}
		if err := move([]string{"pending"}, "review", ""); err != nil {
			return err
		}
		design, commit := devBase(w.Step)
		snapDev, _ := json.Marshal(dev)
		res, err := tx.ExecContext(ctx, `INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'waiting_start')`,
			w.ID, StepDevelop, dev.ID, string(snapDev), w.Step.Round+1, devInput(design, commit, 0))
		if err != nil {
			return err
		}
		next, _ := res.LastInsertId()
		if err := newAttempt(ctx, tx, w.ID, next, now); err != nil {
			return err
		}
		text = fmt.Sprintf("你让研发继续做：第 %d 轮没做完，从设计第 %d 版重新开第 %d 轮，在新副本里做。第 %d 轮的副本和交付说明都保留。",
			w.Step.Round, design, w.Step.Round+1, w.Step.Round)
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
		if w.SourceKind == "need" {
			text = "你结束了这个需求。成果和全部记录都保留。"
		}
	case "evidence":
		if w.Revision != a.Revision {
			return Conflict
		}
		t, err := addEvidence(ctx, tx, env, w, a.Checks, now)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=? AND revision=?", now, w.ID, a.Revision); err != nil {
			return err
		}
		text = t
	case "report":
		late := w.State == "cancelled" || w.Step.Attempt.State == "abandoned"
		if !late {
			reason := "验收结论：" + verdict + "（手动回填，只供你核对）"
			if w.SourceKind == "need" {
				reason = needReason(w, verdict, "手动回填")
			}
			if err := move([]string{"waiting", "ready", "unclear"}, "pending", reason); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='reported' WHERE id=?", attempt); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='reported' WHERE id=?", step); err != nil {
				return err
			}
			text = "收到手动回填的验收报告，结论「" + verdict + "」，已核对任务、步骤、尝试、验收人和版本。没有可信的执行证据，只供你核对，不会触发任何授权。"
			if w.SourceKind == "need" {
				text = needReported(w, verdict, "", false) + "没有可信的执行证据。"
			}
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
		if !late {
			if err := recordDesign(ctx, tx, w, string(report), screens, "manual", now); err != nil {
				return err
			}
			if err := recordProduct(ctx, tx, w, prod, "manual", now); err != nil {
				return err
			}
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
	if a.Kind == "report" && w.SourceKind == "need" && w.Step.Kind == StepDesign {
		if done, err := redoRechoice(ctx, db, env, w.ID); err != nil || done {
			return err
		}
		if err := AutoAnswer(ctx, db, env, w.ID); err != nil {
			return err
		}
		if err := AutoApprove(ctx, db, env, w.ID); err != nil {
			return err
		}
	}
	if a.Kind == "report" && w.SourceKind == "need" && w.Step.Kind == StepDevelop {
		if fixed, err := SelfCheck(ctx, db, env, w.ID); err != nil || fixed {
			return err
		}
		if err := AutoPass(ctx, db, env, w.ID); err != nil {
			return err
		}
	}
	if a.Kind == "report" && w.SourceKind == "need" && (checkKind(w.Step.Kind) || w.Step.Kind == StepFix) {
		// A report handed in by hand moves the loop on like one collected.
		if _, err := Advance(ctx, db, env, w.ID); err != nil {
			return err
		}
	}
	if (a.Kind == "close" || a.Kind == "cancel") && w.SourceKind == "need" {
		// 做完再加: what was saved for after this need starts now.
		if _, err := StartFollowUps(ctx, db, env, w.ID); err != nil {
			return err
		}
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

// releaseLabelInto names a need in the list by its newest release plan
// (待你授权, 发布中, 已上线…): its rollback when that one is in effect.
// A void or cancelled plan leaves the assessment's name.
func releaseLabelInto(ctx context.Context, q querier, w *Work) error {
	rs, err := ReleasesOf(ctx, q, w.ID)
	if err == nil {
		labelByRelease(w, rs)
	}
	return err
}

func labelByRelease(w *Work, rs []Release) {
	if len(rs) == 0 {
		return
	}
	r := rs[0]
	if rb := r.Rollback; rb != nil && rb.State != "void" && rb.State != "cancelled" {
		r = *rb
	}
	if r.State == "cancelled" {
		return
	}
	w.Label = r.Label
	if r.Kind == "rollback" && r.State == "plan" {
		w.Label = "待你确认回滚"
	}
	if r.State == "void" {
		w.ReleaseVoid = r.VoidKind
	}
}

// assessInto sets w's assessment and names its state by it while the need
// is in its test loop.
func assessInto(ctx context.Context, q querier, w *Work, handoff string) error {
	if w.Step == nil || !(checkKind(w.Step.Kind) || w.Step.Kind == StepFix || solo(w) && w.Step.Kind == StepDevelop) {
		return nil
	}
	a, err := Assess(ctx, q, w, handoff)
	if err != nil {
		return err
	}
	w.Assessment = a
	if a != nil && a.Label != "" && (w.State == "pending" || w.State == "unclear") {
		w.Label = a.Label
	}
	return nil
}
