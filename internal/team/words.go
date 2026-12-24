package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
)

// Fixed words (需求 70, router.TeamWord): a reply to a team card that is
// one of them is done by AgentRelay itself, without calling a model.
const (
	WordPause    = "pause"
	WordResume   = "resume"
	WordCancel   = "cancel"
	WordFirst    = "first"
	WordProgress = "progress"
)

// RecordCard notes that the platform message id is a card of task (for a
// later reply quoting it).
func RecordCard(ctx context.Context, db *sql.DB, platformID string, task, at int64) error {
	if platformID == "" || task == 0 { // negative: a long-term team's report (the check)
		return nil
	}
	_, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO team_card_msg(platform_id,task_id,at) VALUES(?,?,?)", platformID, task, at)
	return err
}

// CardTask is the task of a team card by its platform message id (0 when
// it is not one).
func CardTask(ctx context.Context, db *sql.DB, platformID string) (int64, error) {
	var id int64
	err := db.QueryRowContext(ctx, "SELECT task_id FROM team_card_msg WHERE platform_id=?", platformID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	return id, err
}

// DoWord carries a fixed word out on task (from the phone): request is
// the channel's event key (a repeated delivery does nothing again). The
// answer is the reply's title and text.
//
// WordChange carries text, the owner's change to a need (中途改需求); the
// answers to it are WordReplan, WordLater and WordDrop.
func DoWord(ctx context.Context, db *sql.DB, env Env, task int64, word, request, text string) (string, string, error) {
	w, err := load(ctx, db, task)
	if err != nil {
		return "", "", err
	}
	title := "AI 团队 · " + Code(task)
	if w.State == "cancelled" || w.State == "closed" {
		return title, Code(task) + " 已经" + map[string]string{"cancelled": "取消", "closed": "结束"}[w.State] + "了，这次没有做什么。", nil
	}
	req := "word-" + digest([]byte(request))[:40]
	act := func(kind, done string) (string, string, error) {
		err := Act(ctx, db, env, w.TeamID, Action{Task: task, Revision: w.Revision, Kind: kind, Request: req})
		var bad Invalid
		if errors.As(err, &bad) {
			return title, string(bad), nil
		}
		if err != nil {
			return "", "", err
		}
		return title, done, nil
	}
	switch word {
	case WordPause:
		if w.State == "paused" {
			return title, Code(task) + " 已经暂停了。说「继续」接着做。", nil
		}
		done := Code(task) + " 已暂停，不再自动开始新的工作。说「继续」接着做。"
		if w.State == "running" {
			done = Code(task) + " 这一轮做完后暂停，不再开始新的工作。"
		}
		return act("pause", done)
	case WordResume:
		if w.State != "paused" {
			return title, Code(task) + " 没有暂停，现在是「" + stateLabel(w) + "」。", nil
		}
		return act("resume", Code(task)+" 已恢复，接着做。")
	case WordCancel:
		return act("cancel", Code(task)+" 已取消。已写的代码和文件留在原处，之后送回的结果只记入历史。")
	case WordFirst:
		res, err := db.ExecContext(ctx, "UPDATE team_task SET urgent_at=?,updated_at=? WHERE id=? AND urgent_at=0", env.now(), env.now(), task)
		if err != nil {
			return "", "", err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return title, Code(task) + " 已经排在前面了。", nil
		}
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return "", "", err
		}
		defer tx.Rollback()
		if err := event(ctx, tx, task, 0, 0, "urgent", "", "你在手机上说「先做」：排到最前面，前面正在做的这一轮做完后先做它。", env.now()); err != nil {
			return "", "", err
		}
		if err := tx.Commit(); err != nil {
			return "", "", err
		}
		return title, Code(task) + " 已插队到最前面：正在做的不打断，空出来就先做它。", nil
	case WordProgress:
		return title, progressText(ctx, db, env, w), nil
	case WordChange, WordReplan, WordLater, WordDrop:
		if w.SourceKind != "need" {
			return title, Code(task) + " 是验收任务，没有需求可以改。要指挥它，长按卡片回复「暂停」「继续」「取消」「先做」或「进度」。", nil
		}
		var out string
		if word == WordChange {
			out, err = proposeChange(ctx, db, env, w, text, req)
		} else {
			out, err = decideChange(ctx, db, env, w, word, req)
		}
		if err != nil {
			return "", "", err
		}
		return title, out, nil
	}
	return "", "", Invalid("无法识别这项操作。")
}

func stateLabel(w *Work) string {
	if w.SourceKind == "need" {
		return needStateName(w)
	}
	return stateNames[w.State]
}

// progressText is where a task is, in a few lines (no model).
func progressText(ctx context.Context, db *sql.DB, env Env, w *Work) string {
	full, err := GetWork(ctx, db, w.TeamID, w.ID, env.Handoff)
	if err == nil {
		w = full
	}
	var b strings.Builder
	fmt.Fprintf(&b, "**%s · %s**\n%s", Code(w.ID), w.Title, w.Label)
	if w.Label == "" {
		b.WriteString(stateLabel(w))
	}
	if w.Step != nil {
		fmt.Fprintf(&b, "\n**谁在做**：%s", w.Step.Member.Name)
	}
	if w.Reason != "" {
		fmt.Fprintf(&b, "\n%s", clipRunes(oneLine(w.Reason), 200))
	}
	var last []string
	rows, err := db.QueryContext(ctx, "SELECT text FROM team_event WHERE task_id=? ORDER BY id DESC LIMIT 3", w.ID)
	if err == nil {
		for rows.Next() {
			var t string
			if rows.Scan(&t) == nil {
				last = append(last, "· "+clipRunes(oneLine(t), 80))
			}
		}
		rows.Close()
	}
	if len(last) > 0 {
		b.WriteString("\n**最近**：\n" + strings.Join(last, "\n"))
	}
	b.WriteString("\n（本机直接查的，没有调用 AI）")
	return b.String()
}
