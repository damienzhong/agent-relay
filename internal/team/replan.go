package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// 中途改需求 (需求 41, v7 03-phone-c ⑪): a reply to a need's card that is
// not a fixed word is a change to the need. AgentRelay says, without a
// model, what has to be done again and how long the steps done so far
// took; the owner answers with a fixed word: 按新计划做, 做完再加 or 先不加.
const (
	WordChange = "change" // the reply's text is the change
	WordReplan = "replan" // 按新计划做
	WordLater  = "later"  // 做完再加
	WordDrop   = "drop"   // 先不加
)

// maxChangeRunes bounds a change.
const maxChangeRunes = 2000

// proposeChange keeps a change to need w (the latest one waits; an
// earlier one waiting is superseded) and says what a new plan means.
func proposeChange(ctx context.Context, db *sql.DB, env Env, w *Work, text, req string) (string, error) {
	text = strings.TrimSpace(text)
	if utf8.RuneCountInString(text) > maxChangeRunes {
		return fmt.Sprintf("一次最多 %d 个字，分几次说。", maxChangeRunes), nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	now := env.now()
	r, err := tx.ExecContext(ctx, `INSERT INTO team_change(task_id,text,state,dedupe,created_at) VALUES(?,?,'proposed',?,?)
 ON CONFLICT(dedupe) DO NOTHING`, w.ID, text, req, now)
	if err != nil {
		return "", err
	}
	if n, _ := r.RowsAffected(); n == 1 {
		id, _ := r.LastInsertId()
		if _, err := tx.ExecContext(ctx, "UPDATE team_change SET state='superseded',decided_at=? WHERE task_id=? AND state='proposed' AND id<>?", now, w.ID, id); err != nil {
			return "", err
		}
		if err := event(ctx, tx, w.ID, 0, 0, "change", "", "你在手机上改了需求：「"+clipRunes(oneLine(text), 120)+"」。AgentRelay 列出了要返工的部分，等你定。", now); err != nil {
			return "", err
		}
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	return replanText(ctx, db, env, w), nil
}

// ChangeCard: the text of a reply to a need's card that is a change waits
// for the owner's answer: the phone draws it with 按新计划做, 先不加 and 做完
// 这个再加 (a card, not a plain reply).
func ChangeCard(text string) bool { return strings.HasPrefix(text, "需求变了，计划要重排") }

// newPlans are the steps of a need's flow, the owner's gates marked.
var newPlans = map[string]string{NeedFeature: "方案（你看）› 设计稿（你看）› 开发 › 测试 › 合进 main", NeedSmall: "开发 › 测试 › 合进 main",
	NeedFix: "复现和修 › 复验 › 合进 main", NeedSolo: "研发做完自测 › 你看结果 · 合进 main", NeedResearch: "调研出报告 › 你看结论"}

// replanText is what a change means for need w: the work done that is
// done again, the new plan and what it costs more (多花约): the time and
// credits the steps to do again took, as a share of the month's credits
// when it is known.
func replanText(ctx context.Context, db *sql.DB, env Env, w *Work) string {
	var b strings.Builder
	b.WriteString("需求变了，计划要重排。\n")
	redo := reworkOf(ctx, db, w)
	if len(redo) == 0 {
		b.WriteString("要返工：没有，产品成员还没交出方案，直接带上这句话。\n")
	} else {
		b.WriteString("要返工：\n")
		for _, r := range redo {
			b.WriteString("· " + r + "\n")
		}
	}
	plan := newPlans[needFlowOr(w.NeedFlow)]
	if len(redo) > 0 && needFlowOr(w.NeedFlow) != NeedFeature {
		plan = newPlans[NeedFeature] // what was done is redone from the plan (replan)
	}
	b.WriteString("新计划：" + plan + "\n")
	b.WriteString(extraText(ctx, db, env, w, len(redo) > 0) + "\n")
	b.WriteString("点下面的按钮，或长按这张卡片回复：按新计划做 / 做完再加 / 先不加")
	return b.String()
}

// extraText is 多花约 X，额度多约 Y%: what the work done so far took, which
// a new plan does again.
func extraText(ctx context.Context, db *sql.DB, env Env, w *Work, redo bool) string {
	if !redo {
		return "多花：几乎不多花，还没有要重做的。"
	}
	var ms int64
	var credits float64
	_ = db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN ended_at>started_at AND started_at>0 THEN ended_at-started_at ELSE 0 END),0), COALESCE(SUM(credits),0)
 FROM team_run WHERE task_id=?`, w.ID).Scan(&ms, &credits)
	if ms == 0 && credits == 0 {
		return "多花：前面几步是在 IDE 里手动做的，AgentRelay 没有记到用时和额度，没法估。"
	}
	out := "多花约 " + spentText(ms)
	var limit float64
	if env.Quota != nil {
		_, limit = env.Quota()
	}
	switch {
	case credits > 0 && limit > 0:
		pct := credits / limit * 100
		if pct < 0.1 {
			out += "，额度多约不到 0.1%"
		} else {
			out += "，额度多约 " + strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.1f", pct), "0"), ".") + "%"
		}
	case credits > 0:
		out += "，额度多约 " + creditsText(credits) + " credits"
	}
	return out + "（照前面几步实际用的估）。"
}

// reworkOf is the work of need w done so far that a change makes the team
// do again, in words.
func reworkOf(ctx context.Context, db *sql.DB, w *Work) []string {
	var plans, designs, devs, checks int
	_ = db.QueryRowContext(ctx, `SELECT
 COALESCE(SUM(kind='design' AND input_version LIKE 'plan-v%' AND state='reported'),0),
 COALESCE(SUM(kind='design' AND input_version NOT LIKE 'plan-v%' AND state='reported'),0),
 COALESCE(SUM(kind='develop' AND state<>'waiting_start'),0),
 COALESCE(SUM(kind IN ('acceptance','fix','recheck')),0)
 FROM team_step WHERE task_id=?`, w.ID).Scan(&plans, &designs, &devs, &checks)
	var out []string
	if plans > 0 {
		out = append(out, "方案：按改过的需求重出一版，你再看一次")
	}
	if designs > 0 {
		out = append(out, "设计稿：跟着方案重画，你再看一次")
	}
	if devs > 0 {
		out = append(out, "开发：已写的代码留在研发的副本和分支上，按新设计稿重做")
	}
	if checks > 0 {
		out = append(out, "测试：做完后重新测")
	}
	return out
}

func spentText(ms int64) string {
	d := time.Duration(ms) * time.Millisecond
	switch {
	case d < time.Minute:
		return "不到 1 分钟"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 小时 %d 分钟", int(d.Hours()), int(d.Minutes())%60)
}

func creditsText(v float64) string {
	return strings.TrimSuffix(strings.TrimRight(fmt.Sprintf("%.2f", v), "0"), ".")
}

// pendingChange is the change of task waiting for the owner.
func pendingChange(ctx context.Context, db *sql.DB, task int64) (id int64, text string, err error) {
	err = db.QueryRowContext(ctx, "SELECT id,text FROM team_change WHERE task_id=? AND state='proposed' ORDER BY id DESC LIMIT 1", task).Scan(&id, &text)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", nil
	}
	return id, text, err
}

// decideChange carries the owner's answer to the waiting change of need w.
func decideChange(ctx context.Context, db *sql.DB, env Env, w *Work, word, req string) (string, error) {
	id, text, err := pendingChange(ctx, db, w.ID)
	if err != nil {
		return "", err
	}
	if id == 0 {
		return Code(w.ID) + " 没有等你定的需求变化。要改需求，长按这张卡片直接说要改什么。", nil
	}
	mark := func(state, what string) error {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		r, err := tx.ExecContext(ctx, "UPDATE team_change SET state=?,decided_at=? WHERE id=? AND state='proposed'", state, env.now(), id)
		if err != nil {
			return err
		}
		if n, _ := r.RowsAffected(); n == 1 {
			if err := event(ctx, tx, w.ID, 0, 0, "change_"+state, "", what, env.now()); err != nil {
				return err
			}
		}
		return tx.Commit()
	}
	switch word {
	case WordDrop:
		if err := mark("dropped", "你说「先不加」：这次需求变化不做，计划不变。"); err != nil {
			return "", err
		}
		return "好，先不加。" + Code(w.ID) + " 按原计划接着做。", nil
	case WordLater:
		product, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "product")
		if err != nil {
			return "", err
		}
		if product == nil {
			return "这个模块没有产品成员，没法存成新需求。请回到电脑上处理。", nil
		}
		next, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: w.TeamID, ModuleID: w.ModuleID, MemberID: product.ID, Draft: true,
			Goal: text + "\n\n（接在 " + Code(w.ID) + "「" + w.Title + "」之后做。）", Request: req + "-l"})
		var bad Invalid
		if errors.As(err, &bad) {
			return string(bad), nil
		}
		if err != nil {
			return "", err
		}
		if _, err := db.ExecContext(ctx, "UPDATE team_change SET follow_task=? WHERE id=?", next, id); err != nil {
			return "", err
		}
		if err := mark("later", "你说「做完再加」：存成了新需求的草稿 "+Code(next)+"，"+Code(w.ID)+" 按原计划接着做，结束后自动交给产品成员。"); err != nil {
			return "", err
		}
		return fmt.Sprintf("好，%s 按原计划接着做。这句话存成了新需求 %s，%s 结束后它会自动交给产品成员开工。", Code(w.ID), Code(next), Code(w.ID)), nil
	case WordReplan:
		return replan(ctx, db, env, w, id, text, req, mark)
	}
	return "", Invalid("无法识别这项操作。")
}

// replan does need w again with the change: a plan or design waiting for
// the owner is sent back with it (提出修改); a product member still
// writing reads it before it hands in (插一句话); a need past its designs
// is cancelled (its code stays) and given again as a new need with the
// change, from its plan.
func replan(ctx context.Context, db *sql.DB, env Env, w *Work, id int64, text, req string, mark func(string, string) error) (string, error) {
	if w.Step != nil && w.Step.Kind == StepDesign {
		if w.State == "pending" {
			d, err := DecideDesign(ctx, db, env, w.TeamID, Decide{Task: w.ID, Step: w.Step.ID, Kind: "revise", Request: req + "-r", Text: text, Channel: "phone"})
			var bad Invalid
			if err == nil && d.Done {
				if err := mark("replanned", "你说「按新计划做」：这一版退回产品成员，按改过的需求重出。"); err != nil {
					return "", err
				}
				return "好，按新计划做。这一版退回给产品成员，带上你改的需求重出一版，出完再请你看。", nil
			}
			if err != nil && !errors.As(err, &bad) {
				return "", err
			}
		}
		if w.State == "running" || w.State == "ready" {
			if err := AddAside(ctx, db, w.Step.Member.ID, text, "change-"+req[:min(len(req), 40)], time.UnixMilli(env.now())); err != nil {
				var bad Invalid
				if errors.As(err, &bad) {
					return string(bad), nil
				}
				return "", err
			}
			if err := mark("replanned", "你说「按新计划做」：产品成员正在出稿，这句话在它交稿前带给它。"); err != nil {
				return "", err
			}
			return "好，按新计划做。产品成员正在出稿，它交稿前会先读到你改的需求，照着改了再交。", nil
		}
	}
	product, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "product")
	if err != nil {
		return "", err
	}
	if product == nil {
		return "这个模块没有产品成员，没法从方案重新开始。请回到电脑上处理。", nil
	}
	if err := Act(ctx, db, env, w.TeamID, Action{Task: w.ID, Revision: w.Revision, Kind: "cancel", Request: req + "-c"}); err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return string(bad), nil
		}
		return "", err
	}
	goal := w.Goal + "\n\n【中途改的需求】\n" + text + "\n\n（" + Code(w.ID) + " 按原需求做到一半，已取消；已写的代码留在研发的副本和分支上，可以参考。）"
	next, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: w.TeamID, ModuleID: w.ModuleID, MemberID: product.ID, Manual: w.Mode == "manual", Goal: goal, Request: req + "-n"})
	if err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return Code(w.ID) + " 已取消，但新需求没建起来：" + string(bad) + " 请回到电脑上处理。", nil
		}
		return "", err
	}
	if err := mark("replanned", "你说「按新计划做」：这个需求取消，带上改过的需求重新交给团队，是 "+Code(next)+"。"); err != nil {
		return "", err
	}
	return fmt.Sprintf("好，按新计划做：%s 已取消（代码留在分支上），带上你改的需求重新交给团队，是 %s，从方案开始，出完方案再请你看。", Code(w.ID), Code(next)), nil
}

// StartFollowUps starts the needs saved with 做完再加 on task, once task
// ended (结束 or 取消): each draft is confirmed and goes to its product
// member as if the owner clicked 确认草稿. A draft the owner already
// started or removed is left as it is. It answers the codes started.
func StartFollowUps(ctx context.Context, db *sql.DB, env Env, task int64) ([]string, error) {
	var state string
	if err := db.QueryRowContext(ctx, "SELECT state FROM team_task WHERE id=?", task).Scan(&state); err != nil {
		return nil, err
	}
	if state != "closed" && state != "cancelled" {
		return nil, nil
	}
	rows, err := db.QueryContext(ctx, "SELECT id,follow_task FROM team_change WHERE task_id=? AND state='later' AND follow_task<>0 AND follow_started=0 ORDER BY id", task)
	if err != nil {
		return nil, err
	}
	type follow struct{ change, task int64 }
	var fs []follow
	for rows.Next() {
		var f follow
		if err := rows.Scan(&f.change, &f.task); err != nil {
			rows.Close()
			return nil, err
		}
		fs = append(fs, f)
	}
	rows.Close()
	var started []string
	for _, f := range fs {
		r, err := db.ExecContext(ctx, "UPDATE team_change SET follow_started=1 WHERE id=? AND follow_started=0", f.change)
		if err != nil {
			return started, err
		}
		if n, _ := r.RowsAffected(); n != 1 {
			continue // another caller took it
		}
		d, err := load(ctx, db, f.task)
		if err != nil || d.State != "draft" {
			continue
		}
		err = Act(ctx, db, env, d.TeamID, Action{Task: d.ID, Revision: d.Revision, Kind: "confirm", Request: fmt.Sprintf("follow-%d-%d", f.change, f.task)})
		var bad Invalid
		if errors.As(err, &bad) {
			continue
		}
		if err != nil {
			return started, err
		}
		started = append(started, Code(d.ID))
	}
	return started, nil
}
