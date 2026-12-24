package team

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
)

// 交给它定的事 (v7 第 8 步, 需求 34, 13d-delegate, 手机 ㉗～㉚): what the owner
// handed to AgentRelay to decide. This version has one kind: the product
// member's questions, answered with the recommended option when every
// question has exactly one. It is learned only from the owner's own
// answers: after HabitRun answers in a row that all took the recommended
// option, it is proposed, and it holds only once the owner says so. Every
// decision made this way is told with a card (按你的习惯选了 A) and can be
// changed (改选): the product member redoes that version with the new
// answer. The team's gates that are off (设计稿要我看, 发布前要我看) are
// listed with it; taking one back turns the gate on. No model is called.

// HabitRun is how many answers in a row, all the recommended option, make
// a proposal (主人定的 8).
const HabitRun = 8

// Delegation kinds.
const KindRecommended = "recommended"

// Delegation is one thing handed over (or proposed).
type Delegation struct {
	ID      int64  `json:"id"`
	TeamID  int64  `json:"team"`
	Team    string `json:"team_name"`
	Kind    string `json:"kind"`
	State   string `json:"state"` // proposed, active, declined, revoked
	Why     string `json:"why"`
	Channel string `json:"channel"`
	At      int64  `json:"at"`
	Decided int64  `json:"decided_at"`
	Uses    int    `json:"uses"`
	Changed int    `json:"changed"`
}

// DelegatedUse is one decision made for the owner.
type DelegatedUse struct {
	ID        int64      `json:"id"`
	TeamID    int64      `json:"team"`
	Team      string     `json:"team_name"`
	Task      int64      `json:"task"`
	Code      string     `json:"code"`
	Title     string     `json:"title"`
	Step      int64      `json:"step"`
	Questions []Question `json:"questions"`
	Answers   []Answer   `json:"answers"`
	Rechoice  []Answer   `json:"rechoice,omitempty"`
	ReState   string     `json:"rechoice_state"` // "", pending, done
	At        int64      `json:"at"`
}

// DelegateCard is a phone card of 交给它定的事: a decision made (Use), or
// a proposal (Proposal).
type DelegateCard struct {
	Use      *DelegatedUse
	Proposal *Delegation
}

var delegateHook atomic.Value

// OnDelegate sets the function told of each decision made and each
// proposal (the app posts the phone card).
func OnDelegate(fn func(context.Context, DelegateCard)) { delegateHook.Store(fn) }

func tellDelegate(ctx context.Context, c DelegateCard) {
	if fn, _ := delegateHook.Load().(func(context.Context, DelegateCard)); fn != nil {
		fn(ctx, c)
	}
}

// recommendedOf is the recommended option of each question; false when a
// question has none or more than one.
func recommendedOf(qs []Question) (map[string]string, bool) {
	if len(qs) == 0 {
		return nil, false
	}
	out := map[string]string{}
	for _, q := range qs {
		n := 0
		for _, o := range q.Options {
			if o.Recommended {
				out[q.Q] = o.Label
				n++
			}
		}
		if n != 1 {
			return nil, false
		}
	}
	return out, true
}

// noteHabit records the owner's own answers to a version's questions, and
// proposes handing them over when the run is long enough.
func noteHabit(ctx context.Context, tx *sql.Tx, w *Work, step int64, qs []Question, answers map[string]string, now int64) error {
	rec, followed := 0, 0
	for _, q := range qs {
		for _, o := range q.Options {
			if o.Recommended {
				rec++
				if strings.TrimSpace(answers[q.Q]) == o.Label {
					followed++
				}
				break
			}
		}
	}
	if _, err := tx.ExecContext(ctx, "INSERT OR IGNORE INTO answer_habit(step_id,team_id,task_id,questions,recommended,followed,at) VALUES(?,?,?,?,?,?,?)",
		step, w.TeamID, w.ID, len(qs), rec, followed, now); err != nil {
		return err
	}
	return maybePropose(ctx, tx, w.TeamID, now)
}

// habitRun is the team's answers in a row, newest back, that all took the
// recommended option: how many questions and how many needs, from when.
func habitRun(ctx context.Context, q querier, teamID int64) (questions, needs int, since int64, err error) {
	rows, err := q.QueryContext(ctx, "SELECT task_id,questions,recommended,followed,at FROM answer_habit WHERE team_id=? ORDER BY at DESC, step_id DESC LIMIT 200", teamID)
	if err != nil {
		return 0, 0, 0, err
	}
	defer rows.Close()
	tasks := map[int64]bool{}
	for rows.Next() {
		var task, at int64
		var n, rec, fol int
		if err := rows.Scan(&task, &n, &rec, &fol, &at); err != nil {
			return 0, 0, 0, err
		}
		if n == 0 || rec != n || fol != n {
			break
		}
		questions += n
		tasks[task] = true
		since = at
	}
	return questions, len(tasks), since, rows.Err()
}

func maybePropose(ctx context.Context, tx *sql.Tx, teamID, now int64) error {
	n, needs, since, err := habitRun(ctx, tx, teamID)
	if err != nil || n < HabitRun {
		return err
	}
	var live int
	// Not again while one is proposed or active, nor after the owner said
	// 还是问我 within this run.
	if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM delegation WHERE team_id=? AND kind=? AND (state IN ('proposed','active') OR (state IN ('declined','revoked') AND decided_at>=?))`,
		teamID, KindRecommended, since).Scan(&live); err != nil || live > 0 {
		return err
	}
	from := time.UnixMilli(since)
	why := fmt.Sprintf("你最近 %d 次回答产品成员的问题，都选了推荐的那个（%d 月 %d 日起，%d 个需求）", n, from.Month(), from.Day(), needs)
	_, err = tx.ExecContext(ctx, "INSERT INTO delegation(team_id,kind,state,why,created_at) VALUES(?,?,'proposed',?,?)", teamID, KindRecommended, why, now)
	return err
}

// ProposalsUnsent are proposals whose card was not posted yet (marked
// posted).
func ProposalsUnsent(ctx context.Context, db *sql.DB) ([]Delegation, error) {
	ds, err := delegations(ctx, db, "d.state='proposed' AND d.sent=0")
	if err != nil {
		return nil, err
	}
	for _, d := range ds {
		if _, err := db.ExecContext(ctx, "UPDATE delegation SET sent=1 WHERE id=?", d.ID); err != nil {
			return nil, err
		}
	}
	return ds, nil
}

// postProposals tells the proposals not posted yet.
func postProposals(ctx context.Context, db *sql.DB) {
	ds, err := ProposalsUnsent(ctx, db)
	if err != nil {
		return
	}
	for i := range ds {
		tellDelegate(ctx, DelegateCard{Proposal: &ds[i]})
	}
}

func delegations(ctx context.Context, q querier, where string, args ...any) ([]Delegation, error) {
	rows, err := q.QueryContext(ctx, `SELECT d.id,d.team_id,COALESCE(t.name,''),d.kind,d.state,d.why,d.channel,d.created_at,d.decided_at,
 (SELECT COUNT(*) FROM delegation_use u WHERE u.delegation_id=d.id),(SELECT COUNT(*) FROM delegation_use u WHERE u.delegation_id=d.id AND u.rechoice_state<>'')
 FROM delegation d LEFT JOIN ai_team t ON t.id=d.team_id WHERE `+where+` ORDER BY d.id DESC`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Delegation{}
	for rows.Next() {
		var d Delegation
		if err := rows.Scan(&d.ID, &d.TeamID, &d.Team, &d.Kind, &d.State, &d.Why, &d.Channel, &d.At, &d.Decided, &d.Uses, &d.Changed); err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// AutoAnswer answers the product member's questions that just came in by
// the owner's habit, when the team handed that over and every question has
// one recommended option. Only once per version (the request is derived
// from the step).
func AutoAnswer(ctx context.Context, db *sql.DB, env Env, task int64) error {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || w.Step == nil || w.Step.Kind != StepDesign || w.State != "pending" || w.Step.State != "reported" {
		return err
	}
	var del int64
	err = db.QueryRowContext(ctx, "SELECT id FROM delegation WHERE team_id=? AND kind=? AND state='active'", w.TeamID, KindRecommended).Scan(&del)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || env.Folder() != nil {
		return err
	}
	designs, err := designsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return err
	}
	var cur *Design
	for i := range designs {
		if designs[i].Step == w.Step.ID {
			cur = &designs[i]
		}
	}
	if cur == nil || cur.Kind != "question" || cur.Changed {
		return nil
	}
	answers, ok := recommendedOf(cur.Questions)
	if !ok {
		return nil
	}
	d, err := DecideDesign(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "answer", Answers: answers, Request: fmt.Sprintf("auto-answer-%d", w.Step.ID), Channel: "auto"})
	var bad Invalid
	if errors.As(err, &bad) || (err == nil && !d.Done) {
		return nil // left for the owner, as before
	}
	if err != nil {
		return err
	}
	qs, _ := json.Marshal(cur.Questions)
	var list []Answer
	for _, q := range cur.Questions {
		list = append(list, Answer{Q: q.Q, A: answers[q.Q]})
	}
	as, _ := json.Marshal(list)
	r, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO delegation_use(delegation_id,team_id,task_id,step_id,questions,answers,at) VALUES(?,?,?,?,?,?,?)",
		del, w.TeamID, w.ID, w.Step.ID, string(qs), string(as), env.now())
	if err != nil {
		return err
	}
	id, _ := r.LastInsertId()
	if n, _ := r.RowsAffected(); n == 1 {
		if u, err := UseOf(ctx, db, id); err == nil {
			tellDelegate(ctx, DelegateCard{Use: &u})
		}
	}
	return nil
}

// Delegated says whether the version step was answered by the habit (its
// card is the delegation's, not the design card).
func Delegated(ctx context.Context, db *sql.DB, step int64) bool {
	var n int
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM delegation_use WHERE step_id=?", step).Scan(&n)
	return n > 0
}

const useCols = `u.id,u.team_id,COALESCE(t.name,''),u.task_id,COALESCE(k.title,''),u.step_id,u.questions,u.answers,u.rechoice,u.rechoice_state,u.at`

func scanUses(rows *sql.Rows) ([]DelegatedUse, error) {
	defer rows.Close()
	out := []DelegatedUse{}
	for rows.Next() {
		var u DelegatedUse
		var qs, as, re string
		if err := rows.Scan(&u.ID, &u.TeamID, &u.Team, &u.Task, &u.Title, &u.Step, &qs, &as, &re, &u.ReState, &u.At); err != nil {
			return nil, err
		}
		u.Code = Code(u.Task)
		_ = json.Unmarshal([]byte(qs), &u.Questions)
		_ = json.Unmarshal([]byte(as), &u.Answers)
		if re != "" {
			_ = json.Unmarshal([]byte(re), &u.Rechoice)
		}
		out = append(out, u)
	}
	return out, rows.Err()
}

const useFrom = ` FROM delegation_use u LEFT JOIN ai_team t ON t.id=u.team_id LEFT JOIN team_task k ON k.id=u.task_id `

// UseOf is decision id.
func UseOf(ctx context.Context, db *sql.DB, id int64) (DelegatedUse, error) {
	rows, err := db.QueryContext(ctx, "SELECT "+useCols+useFrom+"WHERE u.id=?", id)
	if err != nil {
		return DelegatedUse{}, err
	}
	us, err := scanUses(rows)
	if err != nil {
		return DelegatedUse{}, err
	}
	if len(us) == 0 {
		return DelegatedUse{}, sql.ErrNoRows
	}
	return us[0], nil
}

// Rechoose is the owner's 改选 of decision id: answers replace the habit's.
// The product member redoes the version that followed with them: now, when
// it is in; when it comes in, otherwise.
func Rechoose(ctx context.Context, db *sql.DB, env Env, id int64, answers map[string]string, channel string) (string, error) {
	u, err := UseOf(ctx, db, id)
	if errors.Is(err, sql.ErrNoRows) {
		return "找不到这一次了。", nil
	}
	if err != nil {
		return "", err
	}
	if u.ReState != "" {
		return "这一次已经改选过了。", nil
	}
	var list []Answer
	changed := false
	for _, q := range u.Questions {
		a := strings.TrimSpace(answers[q.Q])
		if a == "" {
			for _, x := range u.Answers {
				if x.Q == q.Q {
					a = x.A
				}
			}
		}
		ok := false
		for _, o := range q.Options {
			ok = ok || o.Label == a
		}
		if !ok {
			return "", Invalid("请为「" + clip(q.Q, 40) + "」选一个选项。")
		}
		for _, x := range u.Answers {
			if x.Q == q.Q && x.A != a {
				changed = true
			}
		}
		list = append(list, Answer{Q: q.Q, A: a})
	}
	if !changed {
		return "和按习惯选的一样，没有改。", nil
	}
	w, err := load(ctx, db, u.Task)
	if err != nil {
		return "", err
	}
	// Only while the need is still with the product member: the versions
	// after the answered one, before a design is approved.
	if w.SourceKind != "need" || w.Step == nil || w.Step.Kind != StepDesign || w.Step.ID == u.Step || w.State == "closed" || w.State == "cancelled" {
		return u.Code + " 已经过了出方案和设计稿这一步，改选来不及了。要改，请在需求页提出修改。", nil
	}
	b, _ := json.Marshal(list)
	r, err := db.ExecContext(ctx, "UPDATE delegation_use SET rechoice=?,rechoice_state='pending',rechoice_at=? WHERE id=? AND rechoice_state=''", string(b), env.now(), id)
	if err != nil {
		return "", err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return "这一次已经改选过了。", nil
	}
	done, err := redoRechoice(ctx, db, env, u.Task)
	if err != nil {
		return "", err
	}
	what := changedWords(u.Answers, list)
	if done {
		return "改选了：" + what + "。产品成员已经按之前的回答交了一版，现在按新的回答重出下一版，交上来的那版留着。", nil
	}
	return "改选了：" + what + "。产品成员这一版交上来后，马上按新的回答重出。", nil
}

func changedWords(old, now []Answer) string {
	var out []string
	for i, a := range now {
		if i < len(old) && old[i].A != a.A {
			out = append(out, "「"+clip(a.Q, 30)+"」从「"+old[i].A+"」改成「"+a.A+"」")
		}
	}
	return strings.Join(out, "，")
}

// redoRechoice asks the product member to redo the version in when a
// 改选 waits for it. done says it did.
func redoRechoice(ctx context.Context, db *sql.DB, env Env, task int64) (bool, error) {
	var id int64
	var old, re string
	err := db.QueryRowContext(ctx, "SELECT id,answers,rechoice FROM delegation_use WHERE task_id=? AND rechoice_state='pending' ORDER BY id DESC LIMIT 1", task).Scan(&id, &old, &re)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" || w.Step == nil || w.Step.Kind != StepDesign || w.State != "pending" || w.Step.State != "reported" {
		return false, err
	}
	var before, now []Answer
	_ = json.Unmarshal([]byte(old), &before)
	_ = json.Unmarshal([]byte(re), &now)
	var lines []string
	for _, a := range now {
		lines = append(lines, "「"+a.Q+"」："+a.A)
	}
	text := "你改选了之前按习惯替你定的回答：" + changedWords(before, now) + "。请按新的回答重出这一版：" + strings.Join(lines, "；") + "。"
	d, err := DecideDesign(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "revise", Text: clipRunes(text, 1000), Request: fmt.Sprintf("rechoose-%d", id), Channel: "auto"})
	var bad Invalid
	if errors.As(err, &bad) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if d.Done {
		if _, err := db.ExecContext(ctx, "UPDATE delegation_use SET rechoice_state='done' WHERE id=?", id); err != nil {
			return false, err
		}
	}
	return d.Done, nil
}

// DecideDelegation is the owner's 交给它定 (ok) or 还是问我 on a proposal,
// and 收回 (revoke) of an active one.
func DecideDelegation(ctx context.Context, db *sql.DB, id int64, action, channel string, now time.Time) (string, error) {
	ds, err := delegations(ctx, db, "d.id=?", id)
	if err != nil {
		return "", err
	}
	if len(ds) == 0 {
		return "找不到这一条了。", nil
	}
	d := ds[0]
	at := now.UnixMilli()
	set := func(from, to string) (bool, error) {
		r, err := db.ExecContext(ctx, "UPDATE delegation SET state=?,channel=?,decided_at=? WHERE id=? AND state=?", to, channel, at, id, from)
		if err != nil {
			return false, err
		}
		n, _ := r.RowsAffected()
		return n == 1, nil
	}
	switch action {
	case "accept":
		if ok, err := set("proposed", "active"); err != nil || !ok {
			return stateWords(d), err
		}
		return "交给它定了：" + d.Team + " 的产品成员问问题时，每个问题都有推荐就按推荐选，选完告诉你，可以改选。有一个没推荐就照样问你。随时能在「技能与记忆 → 交给它定的事」里收回。", nil
	case "decline":
		if ok, err := set("proposed", "declined"); err != nil || !ok {
			return stateWords(d), err
		}
		return "好，" + d.Team + " 的产品成员问问题时还是问你。", nil
	case "revoke":
		if ok, err := set("active", "revoked"); err != nil || !ok {
			return stateWords(d), err
		}
		return "收回了：" + d.Team + " 的产品成员问问题时，以后都照样问你。已经替你定了的不变，要改在卡片上点「改选」。", nil
	}
	return "", Invalid("无法识别这项操作。")
}

func stateWords(d Delegation) string {
	return map[string]string{"proposed": "这一条还在等你定。", "active": "这一条已经交给它定了。", "declined": "这一条你选了还是问你。", "revoked": "这一条已经收回了。"}[d.State]
}

// RevokeByWord is 收回 replied to a card of decision use: the delegation
// it was made under.
func RevokeByWord(ctx context.Context, db *sql.DB, use int64, now time.Time) (string, error) {
	var del int64
	if err := db.QueryRowContext(ctx, "SELECT delegation_id FROM delegation_use WHERE id=?", use).Scan(&del); err != nil {
		return "找不到这一次了。", nil
	}
	return DecideDelegation(ctx, db, del, "revoke", "phone", now)
}

// GateItem is a team gate that is off: handed over too.
type GateItem struct {
	TeamID int64  `json:"team"`
	Team   string `json:"team_name"`
	Gate   string `json:"gate"` // design, release
	Uses   int    `json:"uses"`
}

// DelegateView is the tab's data.
type DelegateView struct {
	Proposals []Delegation   `json:"proposals"`
	Active    []Delegation   `json:"active"`
	Gates     []GateItem     `json:"gates"`
	Uses      []DelegatedUse `json:"uses"`
	Run       int            `json:"habit_run"`
}

// DelegateState is the tab's data now: proposals, what is handed over,
// gates off and the past week's decisions.
func DelegateState(ctx context.Context, db *sql.DB, now time.Time) (DelegateView, error) {
	v := DelegateView{Gates: []GateItem{}, Run: HabitRun}
	var err error
	if v.Proposals, err = delegations(ctx, db, "d.state='proposed'"); err != nil {
		return v, err
	}
	if v.Active, err = delegations(ctx, db, "d.state='active'"); err != nil {
		return v, err
	}
	ts, err := List(ctx, db)
	if err != nil {
		return v, err
	}
	for _, t := range ts {
		if !t.Gates.Design {
			var n int
			_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_decision d JOIN team_task k ON k.id=d.task_id WHERE k.team_id=? AND d.kind='approve' AND d.channel='auto'", t.ID).Scan(&n)
			v.Gates = append(v.Gates, GateItem{TeamID: t.ID, Team: t.Name, Gate: "design", Uses: n})
		}
		if !t.Gates.Release {
			var n int
			_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_event e JOIN team_task k ON k.id=e.task_id WHERE k.team_id=? AND e.kind='auto_release' AND e.text LIKE '%自动合进 main%'", t.ID).Scan(&n)
			v.Gates = append(v.Gates, GateItem{TeamID: t.ID, Team: t.Name, Gate: "release", Uses: n})
		}
	}
	rows, err := db.QueryContext(ctx, "SELECT "+useCols+useFrom+"WHERE u.at>=? ORDER BY u.id DESC LIMIT 50", now.Add(-7*24*time.Hour).UnixMilli())
	if err != nil {
		return v, err
	}
	v.Uses, err = scanUses(rows)
	return v, err
}

// TakeBackGate turns a team's gate on again (收回 on a gate item).
func TakeBackGate(ctx context.Context, db *sql.DB, teamID int64, gate string) (string, error) {
	col := map[string]string{"design": "gate_design", "release": "gate_release"}[gate]
	if col == "" {
		return "", Invalid("无法识别这项操作。")
	}
	r, err := db.ExecContext(ctx, "UPDATE ai_team SET "+col+"=1,revision=revision+1 WHERE id=? AND "+col+"=0", teamID)
	if err != nil {
		return "", err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return "这个开关已经开着了。", nil
	}
	if gate == "design" {
		return "收回了：设计稿交上来后又会等你看，批准了研发才开始。", nil
	}
	return "收回了：建议上线后不再自动合进 main，发布都等你批。", nil
}
