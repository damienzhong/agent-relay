package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// 插一句话 (v7 10-session): what the owner says to a member while watching
// it. It never interrupts the step going on; the member's next dispatch
// carries it, word for word, in its prompt (Prepare), and the claim of
// that dispatch records it as delivered.

// Bounds of the asides.
const (
	MaxAsideRunes  = 2000 // one aside
	MaxAsidesWaits = 10   // a member's asides not delivered yet
)

// Aside is one thing the owner said to a member.
type Aside struct {
	ID        int64  `json:"id"`
	Text      string `json:"text"`
	At        int64  `json:"at"`
	Run       int64  `json:"run,omitempty"`       // the dispatch that carried it, 0 while it waits
	Delivered int64  `json:"delivered,omitempty"` // when
	Task      string `json:"task,omitempty"`      // that dispatch's task code
}

// AddAside keeps what the owner said to member; the same key again is the
// same aside. It answers Invalid in words for an empty or too long text, or
// too many waiting.
func AddAside(ctx context.Context, db *sql.DB, member int64, text, key string, now time.Time) error {
	text = strings.TrimSpace(text)
	switch {
	case text == "":
		return Invalid("先写一句要对它说的话。")
	case utf8.RuneCountInString(text) > MaxAsideRunes:
		return Invalid(fmt.Sprintf("一次最多 %d 个字，分几次说。", MaxAsideRunes))
	case key == "" || len(key) > 64:
		return Invalid("这条话缺少编号，刷新页面再发。")
	}
	var n int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_member WHERE id=?", member).Scan(&n); err != nil {
		return err
	}
	if n == 0 {
		return Invalid("找不到这位成员了，刷新一下再试。")
	}
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_aside WHERE member_id=? AND run_id=0", member).Scan(&n); err != nil {
		return err
	}
	if n >= MaxAsidesWaits {
		return Invalid(fmt.Sprintf("已经有 %d 句话等它下次开工时读，先等它读到再说。", n))
	}
	_, err := db.ExecContext(ctx, `INSERT INTO team_aside(member_id,text,dedupe,created_at) VALUES(?,?,?,?)
 ON CONFLICT(dedupe) DO NOTHING`, member, text, fmt.Sprintf("%d:%s", member, key), now.UnixMilli())
	return err
}

// Asides are a member's latest asides, oldest first.
func Asides(ctx context.Context, db *sql.DB, member int64, limit int) ([]Aside, error) {
	rows, err := db.QueryContext(ctx, `SELECT a.id,a.text,a.created_at,a.run_id,a.delivered_at,COALESCE(r.task_id,0) FROM team_aside a
 LEFT JOIN team_run r ON r.id=a.run_id WHERE a.member_id=? ORDER BY a.id DESC LIMIT ?`, member, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Aside
	for rows.Next() {
		var a Aside
		var task int64
		if err := rows.Scan(&a.ID, &a.Text, &a.At, &a.Run, &a.Delivered, &task); err != nil {
			return nil, err
		}
		if task != 0 {
			a.Task = Code(task)
		}
		out = append([]Aside{a}, out...)
	}
	return out, rows.Err()
}

// pendingAsides are a member's asides no dispatch carried yet, oldest first.
func pendingAsides(ctx context.Context, q querier, member int64) ([]Aside, error) {
	rows, err := q.QueryContext(ctx, "SELECT id,text,created_at FROM team_aside WHERE member_id=? AND run_id=0 ORDER BY id", member)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Aside
	for rows.Next() {
		var a Aside
		if err := rows.Scan(&a.ID, &a.Text, &a.At); err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, rows.Err()
}

// asidePrompt is the part of a prompt that carries the asides.
func asidePrompt(as []Aside, loc *time.Location) string {
	if len(as) == 0 {
		return ""
	}
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	b.WriteString("\n\n## 用户插的话（原文）\n用户在旁观你的会话时说了下面这些话。先按这些话调整，再接着做这一步；和任务包冲突时，以用户这些话为准，并在报告里写明你怎么处理的。\n")
	for _, a := range as {
		fmt.Fprintf(&b, "- %s「%s」\n", time.UnixMilli(a.At).In(loc).Format("01-02 15:04"), a.Text)
	}
	return strings.TrimRight(b.String(), "\n")
}

// TakeAsides are the asides the owner said to the member of run while that
// run went on, recorded as carried by it: the runner asks the same session
// once more with them (AsideFollowUp) before the step's report is read, so
// the team does not move on before the member read them. None: nil.
func TakeAsides(ctx context.Context, db *sql.DB, env Env, run int64) ([]Aside, error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	var task, attempt, member, step int64
	if err := tx.QueryRowContext(ctx, `SELECT r.task_id, r.attempt_id, r.member_id, a.step_id FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id WHERE r.id=?`, run).
		Scan(&task, &attempt, &member, &step); err != nil {
		return nil, err
	}
	as, err := pendingAsides(ctx, tx, member)
	if err != nil || len(as) == 0 {
		return nil, err
	}
	now := env.now()
	for _, a := range as {
		if _, err := tx.ExecContext(ctx, "UPDATE team_aside SET run_id=?,delivered_at=? WHERE id=? AND run_id=0", run, now, a.ID); err != nil {
			return nil, err
		}
	}
	text := fmt.Sprintf("你插的 %d 句话在它做完这一步后带给了它：它在同一个会话里再做一轮，读完再交报告，团队等它读完才往下走。", len(as))
	if err := event(ctx, tx, task, step, attempt, "aside", "", text, now); err != nil {
		return nil, err
	}
	return as, tx.Commit()
}

// AsideFollowUp is the turn that brings the asides to a member that just
// finished its step: read them, change the step's work where they ask to,
// and hand the report in again as the package says (report: its path).
func AsideFollowUp(as []Aside, report string, loc *time.Location) string {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	b.WriteString("[AgentRelay · 用户插的话]\n你刚做完这一步。你做的时候，用户在旁观你的会话，插了下面这些话（原文）：\n")
	for _, a := range as {
		fmt.Fprintf(&b, "- %s「%s」\n", time.UnixMilli(a.At).In(loc).Format("01-02 15:04"), a.Text)
	}
	b.WriteString("\n请读完再收尾：要改的，照着改这一步的产出；和任务包冲突时，以用户这些话为准。")
	if report != "" {
		fmt.Fprintf(&b, "然后更新报告 %s（格式和要求同任务包），在报告里写明你怎么处理了这些话。", report)
	}
	b.WriteString("不需要改的，也在报告里写一句你的理解。权限和写入范围不变，最后的回复照任务包的要求写。")
	return b.String()
}

// 手机进成员会话 (team-v10 ⑲～㉒): a member's session as a phone card, a
// reply quoting it is 插一句话, and the member reading what was said comes
// back as a card of its own. All local: no model is called.

// MemberCardBase offsets a member's session card among the team cards a
// reply may quote (team_card_msg.task_id is -(MemberCardBase+member);
// a long-term team's report is -check, far below it).
const MemberCardBase int64 = 1 << 40

// MemberCardID is the team card id of member's session card.
func MemberCardID(member int64) int64 { return -(MemberCardBase + member) }

// MemberOfCard is the member of a team card id, 0 when it is not a
// member's session card.
func MemberOfCard(id int64) int64 {
	if id <= -MemberCardBase {
		return -id - MemberCardBase
	}
	return 0
}

// MemberRef is a member as the phone lists it.
type MemberRef struct {
	ID    int64
	Name  string
	Team  string
	Tool  string
	State string // 在做 · T-3 标题, 空闲…
}

// Members are the members of the AI teams (not the long-term ones), with
// what each does now.
func Members(ctx context.Context, db *sql.DB) ([]MemberRef, error) {
	rows, err := db.QueryContext(ctx, `SELECT m.id,m.name,t.name,m.tool,m.model,
 COALESCE((SELECT tk.id||' '||tk.title FROM team_run r JOIN team_task tk ON tk.id=r.task_id WHERE r.member_id=m.id AND r.state IN ('recorded','sent') ORDER BY r.id DESC LIMIT 1),'')
 FROM team_member m JOIN team_module md ON md.id=m.module_id JOIN ai_team t ON t.id=md.team_id ORDER BY t.id,md.id,m.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []MemberRef
	for rows.Next() {
		var r MemberRef
		var model, doing string
		if err := rows.Scan(&r.ID, &r.Name, &r.Team, &r.Tool, &model, &doing); err != nil {
			return nil, err
		}
		r.Tool, r.State = Assistant(r.Tool, model), "空闲"
		if id, title, ok := strings.Cut(doing, " "); ok {
			r.State = "在做 · T-" + id + " " + clipRunes(title, 20)
		}
		out = append(out, r)
	}
	return out, rows.Err()
}

// FindMember is the member named name (its name, or 团队名的名字), and the
// members to choose from when it is not one: none, or more than one.
func FindMember(ctx context.Context, db *sql.DB, name string) (*MemberRef, []MemberRef, error) {
	all, err := Members(ctx, db)
	if err != nil {
		return nil, nil, err
	}
	name = strings.ToLower(strings.TrimSpace(name))
	var hit []MemberRef
	for _, m := range all {
		if n := strings.ToLower(m.Name); n == name || strings.ToLower(m.Team)+n == name || strings.ToLower(m.Team)+"的"+n == name {
			hit = append(hit, m)
		}
	}
	if len(hit) == 1 {
		return &hit[0], nil, nil
	}
	if len(hit) > 1 {
		return nil, hit, nil
	}
	return nil, all, nil
}

// MemberOfTask is the member of task's current step (0 when none).
func MemberOfTask(ctx context.Context, db *sql.DB, task int64) (int64, error) {
	var m int64
	err := db.QueryRowContext(ctx, "SELECT member_id FROM team_step WHERE id=(SELECT MAX(id) FROM team_step WHERE task_id=?)", task).Scan(&m)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return m, err
}

// AsideSaid is the reply to an aside from the phone: kept, and when the
// member reads it.
func AsideSaid(running bool) string {
	if running {
		return "已记下，不打断它手上这一步。它做完这一步就读到，读完团队才往下走。读到了会告诉你。"
	}
	return "已记下。它现在没在做，下次开工时先读到。读到了会告诉你。"
}

// AsidesByID are the asides of ids, oldest first.
func AsidesByID(ctx context.Context, db *sql.DB, ids []int64) ([]Aside, error) {
	var out []Aside
	for _, id := range ids {
		var a Aside
		err := db.QueryRowContext(ctx, "SELECT id,text,created_at,run_id,delivered_at FROM team_aside WHERE id=?", id).Scan(&a.ID, &a.Text, &a.At, &a.Run, &a.Delivered)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, a)
	}
	return out, nil
}

// AsideRead is the card that the member read what was said: the words
// and its answer (screened, short).
func AsideRead(member, team string, w *Work, as []Aside, reply string, loc *time.Location) (string, string) {
	if loc == nil {
		loc = time.Local
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s**", team)
	if w != nil {
		fmt.Fprintf(&b, " · %s %s", Code(w.ID), w.Title)
	}
	b.WriteString("\n")
	for _, a := range as {
		fmt.Fprintf(&b, "> 你 %s：%s\n", time.UnixMilli(a.At).In(loc).Format("15:04"), clipRunes(oneLine(a.Text), 200))
	}
	if r := strings.TrimSpace(redact.Screen(reply)); r != "" {
		fmt.Fprintf(&b, "**它的回复**：%s", clipRunes(oneLine(r), 400))
	} else {
		b.WriteString("它读完了，这一轮没写回复。")
	}
	return member + " 读到了你插的话", b.String()
}
