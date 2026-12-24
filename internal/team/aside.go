package team

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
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
