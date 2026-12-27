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
	// 换流程: 按新功能做, 按小改动做, 按修问题做, 按一个人干.
	WordFeature = "flow-" + NeedFeature
	WordSmall   = "flow-" + NeedSmall
	WordFix     = "flow-" + NeedFix
	WordSolo    = "flow-" + NeedSolo
)

// switchFlow is 按「X」做 on a need: before its first step has delivered
// anything, the need is cancelled (a running first turn is stopped) and
// handed again with the same words in flow X, to the member X starts
// with. Later, the flow stays: the owner cancels and hands it again.
func switchFlow(ctx context.Context, db *sql.DB, env Env, w *Work, flow, req string) (string, error) {
	name := NeedFlowNames[flow]
	if w.SourceKind != "need" {
		return Code(w.ID) + " 是验收任务，没有流程可以换。", nil
	}
	if needFlowOr(w.NeedFlow) == flow {
		return Code(w.ID) + " 已经是按「" + name + "」走了。", nil
	}
	var steps, reported int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(state='reported'),0) FROM team_step WHERE task_id=?", w.ID).Scan(&steps, &reported); err != nil {
		return "", err
	}
	if steps > 1 || reported > 0 || w.State == "pending" {
		return fmt.Sprintf("%s 第一步已经交了结果，已经开始的活不换流程。想按「%s」做，长按回「取消」，再回到电脑按「%s」重新交。", Code(w.ID), name, name), nil
	}
	role := "dev"
	if flow == NeedFeature {
		role = "product"
	}
	if flow == NeedResearch {
		role = "research"
	}
	lead, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, role)
	if err != nil {
		return "", err
	}
	if lead == nil {
		return "这个模块还没有" + map[string]string{"dev": "研发", "product": "产品", "research": "调研"}[role] + "成员，按「" + name + "」做要先招一位：回到电脑在团队里「交活」时招。", nil
	}
	running := w.State == "running"
	if err := Act(ctx, db, env, w.TeamID, Action{Task: w.ID, Revision: w.Revision, Kind: "cancel", Request: req + "-c"}); err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return string(bad), nil
		}
		return "", err
	}
	// The cancelled one is not a choice the owner kept (FlowPrefs).
	var guess string
	_ = db.QueryRowContext(ctx, "SELECT need_guess FROM team_task WHERE id=?", w.ID).Scan(&guess)
	if _, err := db.ExecContext(ctx, "UPDATE team_task SET need_guess='' WHERE id=?", w.ID); err != nil {
		return "", err
	}
	next, _, err := CreateNeed(ctx, db, env, NeedIntake{TeamID: w.TeamID, ModuleID: w.ModuleID, MemberID: lead.ID, Goal: w.Goal, Flow: flow, Guess: guess, Manual: w.Mode == "manual", Request: req + "-n"})
	if err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return Code(w.ID) + " 已取消，但按「" + name + "」重新交没成功：" + string(bad) + " 请回到电脑上交活。", nil
		}
		return "", err
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return "", err
	}
	defer tx.Rollback()
	if err := event(ctx, tx, w.ID, 0, 0, "reflow", req, fmt.Sprintf("你在手机上说「按%s做」：这件事按「%s」重新交，是 %s。", name, name, Code(next)), env.now()); err != nil {
		return "", err
	}
	if err := tx.Commit(); err != nil {
		return "", err
	}
	stop := ""
	if running {
		stop = "正在做的这一轮已中断，"
	}
	return fmt.Sprintf("好，按「%s」做：%s 已取消，%s同样的话重新交给「%s」，是 %s。%s", name, Code(w.ID), stop, lead.Name, Code(next), flowWords[flow]), nil
}

// FlowHint is the line of a need's first 开始了 notice that names its
// flow and how to change it from the phone ("" for anything else: not a
// need, or past its first step).
func FlowHint(ctx context.Context, q querier, w *Work) string {
	if w.SourceKind != "need" {
		return ""
	}
	var steps, reported int
	if q.QueryRowContext(ctx, "SELECT COUNT(*),COALESCE(SUM(state='reported'),0) FROM team_step WHERE task_id=?", w.ID).Scan(&steps, &reported) != nil || steps != 1 || reported > 0 {
		return ""
	}
	other := NeedFeature
	if needFlowOr(w.NeedFlow) == NeedFeature {
		other = NeedSmall
	}
	return "**按哪种流程走**：" + NeedFlowNames[needFlowOr(w.NeedFlow)] + "。要换，长按这张卡片回一句「按" + NeedFlowNames[other] + "做」（还没交结果前都能换）。"
}

// flowWords say what a flow does next, in a reply.
var flowWords = map[string]string{
	NeedFeature:  "先出方案和设计稿，到关口再找你。",
	NeedSmall:    "研发直接改、自测，做完交给验收。",
	NeedFix:      "研发先复现再修、补回归测试，做完交给验收复验。",
	NeedSolo:     "研发从头做到尾、自测，做完给你看结果；没有单独验收。",
	NeedResearch: "调研成员只读，交一份报告给你看结论；不测试，也不合进 main。",
}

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
	case WordFeature, WordSmall, WordFix, WordSolo:
		out, err := switchFlow(ctx, db, env, w, strings.TrimPrefix(word, "flow-"), req)
		if err != nil {
			return "", "", err
		}
		return title, out, nil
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
