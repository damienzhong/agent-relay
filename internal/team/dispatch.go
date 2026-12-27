package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Automatic dispatch (P2.2). The team runner (internal/teamrun) calls these
// in order: Ready lists what may start, Prepare checks one task and builds
// its job, Claim records the dispatch before anything is sent, Sent marks
// the prompt handed to the CLI, End records how the turn ended and collects
// the report. A dispatch whose outcome is unknown goes to 待核对 and is
// never sent again by itself; one confirmed not sent may be tried again.

// RunBase offsets team dispatches in executor requests (Request.Task,
// Request.Run and the guard's run keys), so they never meet the
// scheduler's own task numbers and run IDs.
const RunBase int64 = 1 << 40

// MaxAutoRetries is how often a dispatch confirmed not sent is tried again
// without the owner.
const MaxAutoRetries = 2

// Run is one dispatch of an attempt's package.
type Run struct {
	ID         int64   `json:"id"`
	Attempt    int64   `json:"attempt"`
	Member     int64   `json:"member"`
	Tool       string  `json:"tool"`
	Session    string  `json:"session"`
	Auto       bool    `json:"auto"`
	State      string  `json:"state"`
	Created    int64   `json:"created"`
	Started    int64   `json:"started"`
	Last       int64   `json:"last"`
	Step       string  `json:"step"`
	Ended      int64   `json:"ended"`
	Credits    float64 `json:"credits"`
	Outcome    string  `json:"outcome"`
	Error      string  `json:"error"`
	PauseAfter bool    `json:"pause_after"`
	StopNow    bool    `json:"stop_now"`
	TookIDE    bool    `json:"took_ide"`
	GaveBack   bool    `json:"gave_back"`
	// Used is what every dispatch of the task used so far (credits).
	Used float64 `json:"used"`
	// Folder is where a Kiro session was opened, for the owner to find it
	// in the IDE (set by the console, "" when unknown).
	Folder string `json:"folder,omitempty"`
}

const runSelect = `SELECT id,attempt_id,member_id,tool,session_id,auto,state,created_at,started_at,last_at,last_step,ended_at,credits,outcome,error,
 pause_after,stop_now,took_ide,gave_back FROM team_run`

func scanRun(row interface{ Scan(...any) error }) (*Run, error) {
	var r Run
	err := row.Scan(&r.ID, &r.Attempt, &r.Member, &r.Tool, &r.Session, &r.Auto, &r.State, &r.Created, &r.Started, &r.Last, &r.Step, &r.Ended,
		&r.Credits, &r.Outcome, &r.Error, &r.PauseAfter, &r.StopNow, &r.TookIDE, &r.GaveBack)
	return &r, err
}

// lastRun is the task's latest dispatch, nil when none.
func lastRun(ctx context.Context, q querier, task int64) (*Run, error) {
	r, err := scanRun(q.QueryRowContext(ctx, runSelect+" WHERE task_id=? ORDER BY id DESC LIMIT 1", task))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	err = q.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE task_id=?", task).Scan(&r.Used)
	return r, err
}

// GetRun reads one dispatch.
func GetRun(ctx context.Context, db *sql.DB, id int64) (*Run, int64, error) {
	r, err := scanRun(db.QueryRowContext(ctx, runSelect+" WHERE id=?", id))
	if err != nil {
		return nil, 0, err
	}
	var task int64
	err = db.QueryRowContext(ctx, "SELECT task_id FROM team_run WHERE id=?", id).Scan(&task)
	return r, task, err
}

// Ready lists the tasks that may start now: 自动开始, not held, with an
// AgentRelay attempt that is prepared; the ones the owner said 先做 first
// (the latest first), then oldest first.
func Ready(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, err := db.QueryContext(ctx, `SELECT t.id FROM team_task t JOIN team_step s ON s.task_id=t.id
 JOIN team_attempt a ON a.id=(SELECT MAX(id) FROM team_attempt WHERE step_id=s.id)
 WHERE t.state='ready' AND t.hold=0 AND a.mode='auto' AND a.state='prepared' ORDER BY t.urgent_at DESC, t.id`)
	if err != nil {
		return nil, err
	}
	return scanInts(rows)
}

func scanInts(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var out []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out = append(out, id)
	}
	return out, rows.Err()
}

// Job is one task ready to be dispatched.
type Job struct {
	Work *Work
	// Member is the member's configuration now (the same as the step's
	// snapshot: a changed one pauses the task instead).
	Member Member
	// Session is the session to continue: the bound one, else the one
	// AgentRelay made for the member before; "" makes a new one.
	Session string
	// Own is set when Session is (or will be) AgentRelay's 专属会话.
	Own     bool
	Project string
	Handoff string
	Prompt  string
	Report  string // the report's absolute path
	// Snapshot is the exported copy of the commit the reviewer works in
	// (a commit task; "" otherwise). The file tools only read it.
	Snapshot string
	// A need's step: WriteDir is the folder the dispatch holds (its own
	// step folder, so isolated copies may run side by side); Writable are
	// the folders its file tools may write in (the design folder, the
	// developer's copy) and Keep the folders no command or tool may delete
	// or move away as a whole.
	WriteDir string
	Writable []string
	Keep     []string
	// Used and Today are the credits this task's dispatches and the
	// member's dispatches since dayStart used.
	Used, Today float64
	// Tries is how many dispatches of this attempt were confirmed not sent.
	Tries int
	// Memories are the rules, preferences, pitfalls and facts the prompt
	// carries (a receipt is kept when it is sent).
	Memories []Rule
	// Asides are what the owner said to the member while watching it, not
	// carried yet: Prompt ends with them, and Claim records them as
	// delivered by this dispatch.
	Asides []int64
}

// Prepare checks task id before a dispatch: still 自动开始, the handoff
// folder, the member unchanged and usable, the budget. problem is the
// everyday reason when it may not start now (nothing is written).
func Prepare(ctx context.Context, db *sql.DB, env Env, id int64, dayStart int64) (*Job, string, error) {
	w, err := load(ctx, db, id)
	if err != nil {
		return nil, "", err
	}
	if w.State != "ready" || w.Step.Attempt == nil || w.Step.Attempt.Mode != "auto" || w.Step.Attempt.State != "prepared" {
		return nil, "", nil
	}
	j := &Job{Work: w, Handoff: env.Handoff}
	var own string
	var visible bool
	err = db.QueryRowContext(ctx, `SELECT t.project,t.ide_visible,COALESCE(a.own_session,'') FROM ai_team t LEFT JOIN team_member a ON a.id=? WHERE t.id=?`, w.Step.MemberID, w.TeamID).
		Scan(&j.Project, &visible, &own)
	if errors.Is(err, sql.ErrNoRows) {
		return j, "团队已被删除。", nil
	}
	if err != nil {
		return nil, "", err
	}
	if visible {
		// Never fall back to the background for a team that wants it seen.
		return j, "团队设置要求在 IDE 里看得到过程，AgentRelay 不在后台开始。请点「换一次尝试」改为在 IDE 里手动开始。", nil
	}
	if err := env.Folder(); err != nil {
		return j, err.Error(), nil
	}
	if w.SourceKind == "commit" {
		rel, ok := snapshotOf(env.Handoff, w)
		if !ok {
			return j, "找不到这次要验收的版本副本了，请点「换一次尝试」重新导出。", nil
		}
		w.Snapshot = filepath.Join(env.Handoff, rel)
		j.Snapshot = w.Snapshot
	}
	if w.SourceKind == "need" {
		// The owner's attachments go to the members as they were added.
		materials, err := materialsOf(ctx, db, w.ID)
		if err != nil {
			return nil, "", err
		}
		for _, m := range materials {
			if sum, _, err := fileSum(env.Handoff, m.Path); err != nil || sum != m.SHA {
				return j, "附件 " + filepath.Base(m.Path) + " 在添加后改过或不见了。请恢复原文件，再点「再试一次」；换了附件的话，请取消这个需求后重新提出。", nil
			}
		}
		dir := filepath.Join(env.Handoff, needDir(w))
		j.WriteDir, j.Writable, j.Keep = dir, []string{dir}, []string{dir}
		if w.Step.Kind == StepTest {
			rel, ok := snapshotOf(env.Handoff, w)
			if !ok {
				return j, "找不到测试副本了，请点「换一次尝试」重新复制。", nil
			}
			// What the owner passed must still be what the developer
			// delivered; the tester reads its own copy of it.
			n, sum, devCopy, err := productOfTest(ctx, db, w)
			if err != nil {
				var bad Invalid
				if errors.As(err, &bad) {
					return j, string(bad), nil
				}
				return nil, "", err
			}
			if _, now, ok := changesOf(env.Handoff, devCopy); !ok || now != sum {
				return j, fmt.Sprintf("成品第 %d 版的研发副本在通过体验后改过或不见了，送测内容和你体验的不一样了，没有交给测试。", n), nil
			}
			w.Snapshot = filepath.Join(env.Handoff, rel)
			j.Snapshot = w.Snapshot
			j.Keep = append(j.Keep, w.Snapshot)
		}
		if w.Step.Kind == StepFix || w.Step.Kind == StepRecheck {
			rel, ok := snapshotOf(env.Handoff, w)
			if !ok {
				return j, "找不到这一步的副本了，请点「换一次尝试」重新复制。", nil
			}
			w.Snapshot = filepath.Join(env.Handoff, rel)
			j.Keep = append(j.Keep, w.Snapshot)
			if w.Step.Kind == StepRecheck {
				// The version rechecked must still be the one recorded.
				_, sum := stepFrom(w.Step)
				if _, now, ok := changesOf(env.Handoff, rel); !ok || now != sum {
					return j, "复验副本和要复验的版本（摘要 " + short(sum) + "）对不上了，没有派发。请点「换一次尝试」重新复制。", nil
				}
				j.Snapshot = w.Snapshot
			}
		}
		if w.Step.Kind == StepDevelop {
			rel, ok := snapshotOf(env.Handoff, w)
			if !ok {
				return j, "找不到研发的独立副本了，请点「换一次尝试」重新导出。", nil
			}
			w.Snapshot = filepath.Join(env.Handoff, rel)
			j.Keep = append(j.Keep, w.Snapshot)
			// The package was made when the owner approved; what was
			// approved must still be what is on disk now.
			designs, err := designsOf(ctx, db, w, env.Handoff)
			if err != nil {
				return nil, "", err
			}
			if _, err := approvedDesign(designs, w); err != nil {
				var bad Invalid
				if errors.As(err, &bad) {
					return j, string(bad), nil
				}
				return nil, "", err
			}
		}
	}
	cur, err := memberIn(ctx, db, w.TeamID, w.ModuleID, w.Step.MemberID)
	if err != nil {
		return nil, "", err
	}
	if d := drift(w.Step.Member, cur); d != "" {
		return j, d, nil
	}
	// The model picked for this task (管家推荐的, 你改过的) runs this
	// step; the member's own configuration is not changed.
	rm, err := taskModel(ctx, db, w.ID, cur.Role)
	if err != nil {
		return nil, "", err
	}
	j.Member = withModel(*cur, rm)
	if env.Member != nil {
		if p := env.Member(ctx, j.Member); p != "" {
			return j, p, nil
		}
	}
	j.Session, j.Own = cur.Session, cur.Session == ""
	if j.Own {
		j.Session = own
	}
	if w.SourceKind == "need" && (w.Step.Kind == StepFix || w.Step.Kind == StepRecheck) {
		// Fixing and rechecking run in a new session of their own: never
		// the test's session, never the developer's; not kept as the
		// member's 专属会话 either.
		j.Session, j.Own = "", false
	}
	if w.SourceKind == "need" && w.Step.Kind == StepTest && j.Session != "" {
		// The tester never continues a session the developer used.
		var n int
		if err := db.QueryRowContext(ctx, `SELECT COUNT(*) FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id
 WHERE r.task_id=? AND s.kind='develop' AND r.tool=? AND r.session_id=?`, w.ID, cur.Tool, j.Session).Scan(&n); err != nil {
			return nil, "", err
		}
		if n > 0 {
			return j, "质量成员的会话是研发在这个需求里用过的，测试要在独立会话里做。请在「成员与会话」里给质量成员换一个会话，或改成专属会话。", nil
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE task_id=?", id).Scan(&j.Used); err != nil {
		return nil, "", err
	}
	if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND created_at>=?", cur.ID, dayStart).Scan(&j.Today); err != nil {
		return nil, "", err
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_run WHERE attempt_id=? AND state='not_sent'", w.Step.Attempt.ID).Scan(&j.Tries); err != nil {
		return nil, "", err
	}
	if cur.Tool == "custom" {
		// Tokens of this member's custom model runs only: the column also
		// holds other members' credits.
		var used, today float64
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE task_id=? AND tool='custom'", id).Scan(&used); err != nil {
			return nil, "", err
		}
		if err := db.QueryRowContext(ctx, "SELECT COALESCE(SUM(credits),0) FROM team_run WHERE member_id=? AND tool='custom' AND created_at>=?", cur.ID, dayStart).Scan(&today); err != nil {
			return nil, "", err
		}
		if cur.PerTask > 0 && used >= float64(cur.PerTask) {
			return j, fmt.Sprintf("这个任务已用 %.0f tokens，达到「%s」的单任务上限 %d tokens。要继续，请在成员配置里提高上限，再点「再试一次」。", used, cur.Name, cur.PerTask), nil
		}
		if cur.Daily > 0 && today >= float64(cur.Daily) {
			return j, fmt.Sprintf("「%s」今天已用 %.0f tokens，达到每日上限 %d tokens。明天会重新计算；要今天继续，请在成员配置里提高上限。", cur.Name, today, cur.Daily), nil
		}
	}
	if cur.Tool == "kiro" {
		if cur.PerTask > 0 && j.Used >= float64(cur.PerTask) {
			return j, fmt.Sprintf("这个任务已用 %s 额度，达到「%s」的单任务上限 %d。要继续，请在成员配置里提高上限，再点「再试一次」。", credits(j.Used), cur.Name, cur.PerTask), nil
		}
		if cur.Daily > 0 && j.Today >= float64(cur.Daily) {
			return j, fmt.Sprintf("「%s」今天已用 %s 额度，达到每日上限 %d。明天会重新计算；要今天继续，请在成员配置里提高上限。", cur.Name, credits(j.Today), cur.Daily), nil
		}
	}
	j.Report = filepath.Join(env.Handoff, reportOf(w))
	j.Prompt = Prompt(w, env.Handoff, j.Project, *cur)
	if j.Memories, err = CarriedMemories(ctx, db, w.TeamID, MemoryBudget); err != nil {
		return nil, "", err
	}
	j.Prompt += rulesPrompt(j.Memories)
	as, err := pendingAsides(ctx, db, cur.ID)
	if err != nil {
		return nil, "", err
	}
	j.Prompt += asidePrompt(as, nil)
	for _, a := range as {
		j.Asides = append(j.Asides, a.ID)
	}
	return j, "", nil
}

func credits(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

// Block keeps a task in 自动开始 with the reason it did not start. hold
// makes it wait for the owner's 再试一次; without it the next event tries
// again (a queue behind another run). The event is written only when the
// reason changes.
func Block(ctx context.Context, db *sql.DB, env Env, id int64, reason string, hold bool) (bool, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	now := env.now()
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET reason=?,hold=?,updated_at=? WHERE id=? AND state='ready' AND (reason<>? OR hold<>?)", reason, hold, now, id, reason, hold)
	if err != nil {
		return false, err
	}
	n, _ := r.RowsAffected()
	if n == 1 {
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1 WHERE id=?", id); err != nil {
			return false, err
		}
		if err := event(ctx, tx, id, 0, 0, "not_started", "", "没有自动开始："+reason, now); err != nil {
			return false, err
		}
	}
	return n == 1, tx.Commit()
}

// TeamOf is the team of task id.
func TeamOf(ctx context.Context, db *sql.DB, id int64) (int64, error) {
	var t int64
	err := db.QueryRowContext(ctx, "SELECT team_id FROM team_task WHERE id=?", id).Scan(&t)
	return t, err
}

// ForgetOwn drops the session AgentRelay made for a member when it is gone,
// so its next task makes a new one.
func ForgetOwn(ctx context.Context, db *sql.DB, member int64, session string) error {
	_, err := db.ExecContext(ctx, "UPDATE team_member SET own_session='' WHERE id=? AND own_session=?", member, session)
	return err
}

// Plan is what a dispatch holds while it runs.
type Plan struct {
	Tool    string
	Session string // "" makes a new session
	// WriteDir is the folder the run may write (the project): one
	// dispatch at a time per folder, like per session.
	WriteDir string
	Auto     bool // an automatic retry of a dispatch not sent
}

func (p Plan) sessionKey(member int64) string {
	if p.Session == "" {
		return fmt.Sprintf("%s:member-%d", p.Tool, member)
	}
	return p.Tool + ":" + p.Session
}

// Claim records the dispatch of job before anything is sent and moves the
// task to 执行中. busy names the task whose dispatch holds the same session
// or folder (nothing is written then).
func Claim(ctx context.Context, db *sql.DB, env Env, job *Job, p Plan) (int64, string, error) {
	w := job.Work
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return 0, "", err
	}
	defer tx.Rollback()
	now := env.now()
	key := p.sessionKey(job.Member.ID)
	r, err := tx.ExecContext(ctx, `INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at)
 VALUES(?,?,?,?,?,?,?,?,'recorded',?)`, w.ID, w.Step.Attempt.ID, job.Member.ID, p.Tool, p.Session, key, p.WriteDir, p.Auto, now)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed") {
			tx.Rollback()
			var other int64
			if e := db.QueryRowContext(ctx, "SELECT task_id FROM team_run WHERE (session_key=? OR write_dir=?) AND state IN ('recorded','sent') LIMIT 1", key, p.WriteDir).Scan(&other); e == nil {
				return 0, Code(other), nil
			}
			return 0, "另一个任务", nil
		}
		return 0, "", err
	}
	run, _ := r.LastInsertId()
	u, err := tx.ExecContext(ctx, "UPDATE team_task SET state='running',reason='',hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='ready' AND revision=?", now, w.ID, w.Revision)
	if err != nil {
		return 0, "", err
	}
	if n, _ := u.RowsAffected(); n != 1 {
		return 0, "", nil // changed meanwhile: nothing recorded
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='started' WHERE id=? AND state='prepared'", w.Step.Attempt.ID); err != nil {
		return 0, "", err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_report' WHERE id=?", w.Step.ID); err != nil {
		return 0, "", err
	}
	where := "新的专属会话里"
	if p.Session != "" {
		where = "会话 " + p.Session + " 里"
	}
	text := fmt.Sprintf("派发%s：%s在%s做这一步（尝试 A-%d），已记下这次派发，正在核对工具和会话。", map[bool]string{true: "（自动重试）", false: ""}[p.Auto], memberWho(job.Member), where, w.Step.Attempt.ID)
	carried := 0
	for _, id := range job.Asides {
		u, err := tx.ExecContext(ctx, "UPDATE team_aside SET run_id=?,delivered_at=? WHERE id=? AND member_id=? AND run_id=0", run, now, id, job.Member.ID)
		if err != nil {
			return 0, "", err
		}
		if n, _ := u.RowsAffected(); n == 1 {
			carried++
		}
	}
	if carried > 0 {
		text += fmt.Sprintf("这次带上了你插的 %d 句话。", carried)
	}
	if err := event(ctx, tx, w.ID, w.Step.ID, w.Step.Attempt.ID, "dispatched", "", text, now); err != nil {
		return 0, "", err
	}
	return run, "", tx.Commit()
}

func memberWho(m Member) string {
	return "「" + m.Name + "」（" + Assistant(m.Tool, m.Model) + " · " + m.ModelText() + "）"
}

// Sent records that the CLI exists and gets the prompt now.
func Sent(ctx context.Context, db *sql.DB, run int64, pid int, at time.Time) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	r, err := tx.ExecContext(ctx, "UPDATE team_run SET state='sent',pid=?,started_at=?,last_at=? WHERE id=? AND state='recorded'", pid, at.UnixMilli(), at.UnixMilli(), run)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n != 1 {
		return tx.Commit()
	}
	var task, attempt int64
	var tool string
	if err := tx.QueryRowContext(ctx, "SELECT task_id,attempt_id,tool FROM team_run WHERE id=?", run).Scan(&task, &attempt, &tool); err != nil {
		return err
	}
	text := "自动开始：" + toolName(tool) + " 已经开始做这一步。"
	if tool == "kiro" {
		text += "AI 团队正在使用这个会话，先别在 IDE 里发消息：IDE 会拒收，面板上却像已发出。"
	}
	if err := event(ctx, tx, task, 0, attempt, "started", "", text, at.UnixMilli()); err != nil {
		return err
	}
	return tx.Commit()
}

// Activity records the run's last output time and step.
func Activity(ctx context.Context, db *sql.DB, run int64, at time.Time, step string) error {
	if step == "" {
		_, err := db.ExecContext(ctx, "UPDATE team_run SET last_at=? WHERE id=? AND state='sent'", at.UnixMilli(), run)
		return err
	}
	_, err := db.ExecContext(ctx, "UPDATE team_run SET last_at=?,last_step=? WHERE id=? AND state='sent'", at.UnixMilli(), clip(step, 120), run)
	return err
}

// SetSession records the session a run works in; a member without a bound
// session keeps the one AgentRelay made for it (专属会话) for its next
// tasks.
func SetSession(ctx context.Context, db *sql.DB, run int64, session string, own bool) error {
	if !sessionRE.MatchString(session) {
		return nil
	}
	var member int64
	var tool string
	if err := db.QueryRowContext(ctx, "SELECT member_id,tool FROM team_run WHERE id=?", run).Scan(&member, &tool); err != nil {
		return err
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_run SET session_id=? WHERE id=?", session, run); err != nil {
		return err
	}
	if own {
		_, err := db.ExecContext(ctx, "UPDATE team_member SET own_session=? WHERE id=? AND tool=? AND session_id='' AND own_session=''", session, member, tool)
		return err
	}
	return nil
}

var sessionRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,127}$`)

// Flags are the owner's requests for a running dispatch.
func Flags(ctx context.Context, db *sql.DB, run int64) (pauseAfter, stopNow bool, err error) {
	err = db.QueryRowContext(ctx, "SELECT pause_after,stop_now FROM team_run WHERE id=?", run).Scan(&pauseAfter, &stopNow)
	return
}

// NotSent records a dispatch that was confirmed not sent (a check before
// the CLI got the prompt failed): the task goes back to 自动开始 with the
// reason; hold waits for the owner.
func NotSent(ctx context.Context, db *sql.DB, env Env, run int64, code, reason string, hold bool) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := env.now()
	var task, attempt int64
	var stop bool
	if err := tx.QueryRowContext(ctx, "SELECT task_id,attempt_id,stop_now FROM team_run WHERE id=?", run).Scan(&task, &attempt, &stop); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_run SET state='not_sent',ended_at=?,outcome='not_sent',error=? WHERE id=? AND state IN ('recorded','sent')", now, code, run); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='prepared' WHERE id=? AND state='started'", attempt); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_start' WHERE id=(SELECT step_id FROM team_attempt WHERE id=?) AND state='waiting_report'", attempt); err != nil {
		return err
	}
	state := "ready"
	if stop {
		hold = true // stopped before it was sent: wait for the owner
		if !strings.HasPrefix(reason, "你停止了") {
			reason = "你停止了这次派发，它还没有发出去"
		}
		reason += "。要开始，请点「再试一次」。"
	}
	r, err := tx.ExecContext(ctx, "UPDATE team_task SET state=?,reason=?,hold=?,revision=revision+1,updated_at=? WHERE id=? AND state='running'", state, reason, hold, now, task)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 1 {
		if err := event(ctx, tx, task, 0, attempt, "not_sent", "", "没有发出去："+reason, now); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Ending is how a dispatch that was sent ended.
type Ending struct {
	// Kind: done (the turn ended), failed (it ended with an error),
	// stopped (the owner stopped it) or unclear (the outcome is unknown).
	Kind    string
	Reply   string
	Credits float64
	Code    string // the executor's error code, for the record
	Reason  string // the everyday reason of failed and unclear
	TookIDE bool
	// GaveBack: the session went back to the Kiro IDE after a stop or
	// failure.
	GaveBack bool
	// Refused is how many actions the team's rules turned down in this
	// dispatch (a fix that tried to write outside its copy stops the
	// automatic fixing).
	Refused int
}

// Result is what End did, for the phone and the console.
type Result struct {
	State   string // the task's state now
	Verdict string // the report's conclusion when it was accepted
	Text    string // the event written
}

// ideHint is what the owner does to see a Kiro turn AgentRelay ran in an
// IDE session (E0: the IDE reads the record again only when reopened).
const ideHint = "在 IDE 里关掉这个会话的标签，再从会话列表打开，就能看到 AgentRelay 做的这一轮。"

// reclaim is what to do with an IDE session AgentRelay took and did not
// give back.
const reclaim = "回到 IDE 在这个会话里发一句话即可恢复（先关掉标签再从会话列表打开）。"

// End records how a sent dispatch ended. A finished turn's report is read
// from the path the package names (else the turn's reply when it is a
// report) and checked like a manual one; when it matches the task goes to
// 待处理 as 「AgentRelay 执行」.
func End(ctx context.Context, db *sql.DB, env Env, run int64, e Ending) (Result, error) {
	var task int64
	var pauseAfter bool
	var tool string
	if err := db.QueryRowContext(ctx, "SELECT task_id,pause_after,tool FROM team_run WHERE id=?", run).Scan(&task, &pauseAfter, &tool); err != nil {
		return Result{}, err
	}
	w, err := load(ctx, db, task)
	if err != nil {
		return Result{}, err
	}
	state := map[string]string{"done": "ended", "failed": "stopped", "stopped": "stopped", "unclear": "unclear"}[e.Kind]
	if state == "" {
		state, e.Kind = "unclear", "unclear"
	}
	now := env.now()
	live := w.State == "running" && w.Run != nil && w.Run.ID == run
	// Read the report outside the transaction (files), only for a turn that
	// ended in a task still waiting for it.
	var report []byte
	var reportSum, verdict, bad string
	const origin = "executed"
	var screens []Screen
	var prod productRec
	if live && e.Kind == "done" {
		report, reportSum, verdict, bad = collect(w, env, e.Reply)
		if bad == "" {
			screens = designRecords(env, w, string(report))
			prod = productRecord(env, w, string(report))
			w.prodDigest = prod.digest
		}
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Result{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE team_run SET state=?,ended_at=?,credits=?,outcome=?,error=?,took_ide=?,gave_back=? WHERE id=? AND state IN ('recorded','sent')",
		state, now, e.Credits, e.Kind, e.Code, e.TookIDE, e.GaveBack, run); err != nil {
		return Result{}, err
	}
	step, attempt := w.Step.ID, w.Step.Attempt.ID
	cost := ""
	if e.Credits > 0 {
		cost = "，用了 " + credits(e.Credits) + " 额度"
	}
	hint := ""
	if tool == "kiro" {
		hint = ideHint
	}
	res := Result{State: w.State}
	if !live {
		// Cancelled (or moved on) meanwhile: only the record.
		res.Text = "任务已不在执行中，这次执行（" + e.Kind + "）只记入历史" + cost + "。"
		if err := event(ctx, tx, task, step, attempt, "late_run", "", res.Text, now); err != nil {
			return Result{}, err
		}
		return res, tx.Commit()
	}
	to, reason, kind := "", "", "run_"+e.Kind
	switch e.Kind {
	case "done":
		if bad == "" {
			to, reason, res.Verdict = "pending", "验收结论："+verdict+"（AgentRelay 执行）", verdict
			if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='reported' WHERE id=?", attempt); err != nil {
				return Result{}, err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='reported' WHERE id=?", step); err != nil {
				return Result{}, err
			}
			if err := artifact(ctx, tx, task, step, attempt, "report", reportOf(w), reportSum, int64(len(report)), origin, false, now); err != nil {
				return Result{}, err
			}
			res.Text = "AgentRelay 执行完了这一步" + cost + "，收到验收报告，结论「" + verdict + "」，已核对任务、步骤、尝试、验收人和版本。" + hint
			if w.SourceKind == "need" {
				if err := recordDesign(ctx, tx, w, string(report), screens, origin, now); err != nil {
					return Result{}, err
				}
				if err := recordProduct(ctx, tx, w, prod, origin, now); err != nil {
					return Result{}, err
				}
				reason, res.Text = needReason(w, verdict, "AgentRelay 执行"), needReported(w, verdict, cost, true)+hint
			}
		} else {
			var asked int
			if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_event WHERE attempt_id=? AND kind='report_fix'", attempt).Scan(&asked); err != nil {
				return Result{}, err
			}
			again := ""
			if asked > 0 {
				again = "已经自动请验收成员改过一次报告开头，"
			}
			to, reason = "waiting", "这一轮做完了，但"+again+bad+"。请让验收成员改好报告后「从任务目录读取报告」，或粘贴回填。"
			res.Text = "AgentRelay 执行完了这一轮" + cost + "，但" + again + bad + "。" + hint
		}
	case "failed":
		to, reason = "ready", "执行失败："+e.Reason+"。"
		res.Text = "这次执行失败了" + cost + "：" + e.Reason + "。" + backText(e)
	case "stopped":
		to, reason = "ready", "你停止了这次执行。"
		res.Text = "已停止这次执行" + cost + "。已做的改动留在原处。" + backText(e) + "接管：" + ideHint + "接着做。"
	case "unclear":
		to, reason = "unclear", "这次执行的结果不明："+e.Reason+"。请到 IDE 里打开这个会话看它做到哪儿：写好了报告就「从任务目录读取报告」；没做完就「换一次尝试」（用新的任务包重新派发）。AgentRelay 不会自己重发。"
		res.Text = "执行结果不明" + cost + "：" + e.Reason + "。已转为待核对，不会自动重发。" + hint
	}
	if to == "ready" {
		// Failed or stopped after it was sent: never again by itself. The
		// package stays the same attempt; 恢复 dispatches it once more.
		if _, err := tx.ExecContext(ctx, "UPDATE team_attempt SET state='prepared' WHERE id=? AND state='started'", attempt); err != nil {
			return Result{}, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_step SET state='waiting_start' WHERE id=?", step); err != nil {
			return Result{}, err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET state='paused',paused_from='ready',reason=?,hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='running'", reason+"恢复后会重新核对并再派发一次。", now, task); err != nil {
			return Result{}, err
		}
		res.State = "paused"
	} else if pauseAfter {
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET state='paused',paused_from=?,reason=?,hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='running'", to, "你暂停了这个任务（这一轮已做完）。"+reason, now, task); err != nil {
			return Result{}, err
		}
		res.State = "paused"
		res.Text += "按你的要求，这一轮做完后已暂停。"
	} else {
		if _, err := tx.ExecContext(ctx, "UPDATE team_task SET state=?,reason=?,hold=0,revision=revision+1,updated_at=? WHERE id=? AND state='running'", to, reason, now, task); err != nil {
			return Result{}, err
		}
		res.State = to
	}
	if err := event(ctx, tx, task, step, attempt, kind, "", res.Text, now); err != nil {
		return Result{}, err
	}
	if err := tx.Commit(); err != nil {
		return res, err
	}
	if w.SourceKind == "need" && w.Step.Kind == StepDesign && res.State == "pending" {
		// 交给它定的事: a 改选 waiting for this version redoes it; questions
		// that all have a recommended option are answered by the habit.
		if done, err := redoRechoice(ctx, db, env, task); err != nil || done {
			return res, err
		}
		if res.Verdict == "需要你决定" {
			if err := AutoAnswer(ctx, db, env, task); err != nil {
				return res, err
			}
		}
	}
	if w.SourceKind == "need" && w.Step.Kind == StepDesign && res.Verdict == "设计完成" && res.State == "pending" {
		// 设计稿要我看 关着: approved by itself, on to the dev member.
		if err := AutoApprove(ctx, db, env, task); err != nil {
			return res, err
		}
	}
	if w.SourceKind == "need" && w.Step.Kind == StepDevelop && res.Verdict == "已完成" && res.State == "pending" {
		// 交付说明先自检: a broken note goes back once, before anyone sees it.
		fixed, err := SelfCheck(ctx, db, env, task)
		if err != nil {
			return res, err
		}
		// 小改动、修问题: no experience gate, on to the tester.
		if !fixed {
			if err := AutoPass(ctx, db, env, task); err != nil {
				return res, err
			}
		}
		// Passed on to the tester: no 等你体验 card.
		if w2, err := load(ctx, db, task); err == nil && w2.State != "pending" {
			res.State = w2.State
		}
	}
	if w.SourceKind == "need" && w.Step.Kind == StepFix && e.Refused > 0 {
		// Tried to write outside its copy: turned down, and automatic
		// fixing stops here (the report, if any, is kept for the record).
		if err := stop(ctx, db, env, task, step, "outside", fmt.Sprintf("这一轮修复有 %d 个动作超出了本轮修复副本，已被拦下。", e.Refused)); err != nil {
			return res, err
		}
	}
	return res, nil
}

func backText(e Ending) string {
	switch {
	case e.TookIDE && e.GaveBack:
		return "会话已还给 IDE。"
	case e.TookIDE:
		return "会话没能还给 IDE：" + reclaim
	}
	return ""
}

// FixRequest decides, for a turn that ended (done) in run, whether
// AgentRelay asks the member in the same session to fix only the
// report's header: the report (the file the package names, else the
// reply) is this attempt's, every task, step, attempt, member and version
// line it has is right, and only its form is wrong (a missing line, a
// conclusion that is not one of the three words). Once per attempt: the
// request is recorded (event report_fix) and a second one is never made.
// A report naming another task, attempt, member or version (错配) is not
// asked about. The prompt is "" when there is nothing to ask.
func FixRequest(ctx context.Context, db *sql.DB, env Env, run int64, reply string) (string, error) {
	var task int64
	if err := db.QueryRowContext(ctx, "SELECT task_id FROM team_run WHERE id=? AND state='sent'", run).Scan(&task); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return "", nil
		}
		return "", err
	}
	w, err := load(ctx, db, task)
	if err != nil || w.State != "running" || w.Run == nil || w.Run.ID != run || w.Step.Attempt == nil {
		return "", err
	}
	if env.Folder() != nil {
		return "", nil
	}
	text := ""
	if _, b, _, err := ReadFile(env.Handoff, reportOf(w)); err == nil {
		text = string(b)
	} else if r := strings.TrimSpace(reply); r != "" && len(r) <= MaxInput {
		text = r
	}
	c := checkReport(w, text)
	if !c.fixable() {
		return "", nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	var asked int
	if err := tx.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_event WHERE attempt_id=? AND kind='report_fix'", w.Step.Attempt.ID).Scan(&asked); err != nil {
		return "", err
	}
	if asked > 0 {
		return "", nil
	}
	note := "报告开头的格式不对（" + strings.Join(c.bad, "；") + "），任务、尝试和版本都对得上。AgentRelay 在同一个会话里请验收成员只改开头几行，不重做验收；这次尝试只请这一次。"
	if err := event(ctx, tx, task, w.Step.ID, w.Step.Attempt.ID, "report_fix", "", note, env.now()); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	path := filepath.Join(env.Handoff, reportOf(w))
	return "这是 AgentRelay 的自动提醒（协作任务 " + Code(w.ID) + "），不是用户发的消息。\n" +
		"你写的验收报告开头格式不对：" + strings.Join(c.bad, "；") + "。\n" +
		"请只改报告 " + path + " 开头的这几行，正文和结论的意思都不要改，不要重做验收，改完就结束这一轮。" +
		"写不进这个文件时，把改好的报告全文作为这一轮的最后回复。\n\n" + headerFormat(w), nil
}

// Resent records the process of a later turn of the same dispatch (the
// request to fix the report's header) as the run's process.
func Resent(ctx context.Context, db *sql.DB, run int64, pid int, at time.Time) error {
	_, err := db.ExecContext(ctx, "UPDATE team_run SET pid=?,last_at=? WHERE id=? AND state='sent'", pid, at.UnixMilli(), run)
	return err
}

// collect reads a finished turn's report: the file the package names,
// else the turn's reply when it is the report (it is then published
// there). bad says what is wrong ("" when it matches).
func collect(w *Work, env Env, reply string) (report []byte, sum, verdict, bad string) {
	if err := env.Folder(); err != nil {
		return nil, "", "", "交接目录不能用了：" + strings.TrimSuffix(err.Error(), "。")
	}
	_, b, s, err := ReadFile(env.Handoff, reportOf(w))
	if err == nil {
		v, problems := reportCheck(w, string(b))
		if len(problems) > 0 {
			return nil, "", "", "报告和这次交接对不上：" + strings.Join(problems, "；")
		}
		return b, s, v, ""
	}
	text := strings.TrimSpace(reply)
	if text != "" && len(text) <= MaxInput {
		if v, problems := reportCheck(w, text); len(problems) == 0 {
			s, _, perr := Publish(env.Handoff, reportOf(w), []byte(text+"\n"))
			if perr != nil {
				return nil, "", "", "报告写不进任务目录：" + strings.TrimSuffix(perr.Error(), "。")
			}
			return []byte(text + "\n"), s, v, ""
		}
	}
	return nil, "", "", "没有在 " + reportOf(w) + " 找到报告，最后的回复也不是报告"
}

// Recover runs once at start, before any dispatch: a dispatch recorded
// but never sent goes back to 自动开始 (it is tried again); one that was
// sent is 待核对, since what it did is unknown.
func Recover(ctx context.Context, db *sql.DB, now time.Time) (retried, unclear int, err error) {
	return RecoverIn(ctx, db, now, Scope{})
}

// RecoverIn is Recover for the teams of s.
func RecoverIn(ctx context.Context, db *sql.DB, now time.Time, s Scope) (retried, unclear int, err error) {
	rows, err := db.QueryContext(ctx, "SELECT r.id,r.state FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE r.state IN ('recorded','sent')"+s.cond("t.team_id"))
	if err != nil {
		return 0, 0, err
	}
	type lost struct {
		id    int64
		state string
	}
	var runs []lost
	for rows.Next() {
		var l lost
		if err := rows.Scan(&l.id, &l.state); err != nil {
			rows.Close()
			return 0, 0, err
		}
		runs = append(runs, l)
	}
	rows.Close()
	env := Env{Now: func() time.Time { return now }}
	for _, l := range runs {
		if l.state == "recorded" {
			if err := NotSent(ctx, db, env, l.id, "restart", "AgentRelay 重启前这次派发还没有发出去，会重新自动开始。", false); err != nil {
				return retried, unclear, err
			}
			retried++
			continue
		}
		if _, err := End(ctx, db, env, l.id, Ending{Kind: "unclear", Code: "restart", Reason: "AgentRelay 在执行过程中停了（退出或重启），没有等到这一轮结束"}); err != nil {
			return retried, unclear, err
		}
		unclear++
	}
	// A task left 执行中 without a live dispatch (should not happen).
	_, err = db.ExecContext(ctx, `UPDATE team_task SET state='unclear',reason='执行状态丢失了，结果不明。请到 IDE 里看看，再决定读取报告或换一次尝试。',revision=revision+1,updated_at=?
 WHERE state='running' AND NOT EXISTS(SELECT 1 FROM team_run r WHERE r.task_id=team_task.id AND r.state IN ('recorded','sent'))`+s.cond("team_id"), now.UnixMilli())
	return retried, unclear, err
}

// ActiveRun is a dispatch under way: recorded (about to start) or sent.
type ActiveRun struct {
	Run     int64
	Task    string // T-12
	Title   string
	Member  string
	Tool    string
	Session string
	Since   time.Time // when it started; when it was recorded until then
}

// ActiveRuns lists the dispatches under way, oldest first. It only reads.
func ActiveRuns(ctx context.Context, db *sql.DB) ([]ActiveRun, error) {
	rows, err := db.QueryContext(ctx, `SELECT r.id, r.task_id, t.title, COALESCE(m.name, ''), r.tool, r.session_id,
		CASE WHEN r.started_at > 0 THEN r.started_at ELSE r.created_at END
		FROM team_run r JOIN team_task t ON t.id = r.task_id LEFT JOIN team_member m ON m.id = r.member_id
		WHERE r.state IN ('recorded', 'sent') ORDER BY r.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ActiveRun
	for rows.Next() {
		var a ActiveRun
		var task, at int64
		if err := rows.Scan(&a.Run, &task, &a.Title, &a.Member, &a.Tool, &a.Session, &at); err != nil {
			return nil, err
		}
		a.Task, a.Since = Code(task), time.UnixMilli(at)
		out = append(out, a)
	}
	return out, rows.Err()
}
