package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"time"
)

// The phone's view of a finished acceptance (P2.3.1): the same version,
// the same checks and the same gaps as the console, and a way to arrange
// the missing checks. Arranging them never calls an AI and authorises
// nothing: what the owner hands in is marked 手动提交.

// Phone options of a result card's buttons.
const (
	PhoneEvidence   = "evidence"   // 查看证据
	PhoneSupplement = "supplement" // 安排补验
	PhoneSteps      = "steps"      // 查看样例与验证步骤
	PhoneLater      = "later"      // 稍后处理
)

// Card is a result card for the phone: Title and Body (Markdown with
// **bold** labels), and whether checks are missing (安排补验 is offered).
// Body is for a card with its buttons (查看证据, 安排补验); Plain is the
// same card for a chat that shows no buttons (a text reply, a DingTalk
// card without a template): its last line names only what can be done
// there, back on the computer. Level says how the card is coloured, by the
// same rule as the console's headline: LevelOK only when the report says
// 通过, has checks, every one ran and none failed, and all of them are
// listed, and the report file is still the one accepted; LevelCaution when
// something is open (a gap, no table, an empty table, rows not listed, a
// report file changed or gone after it was accepted, 需要产品决策);
// LevelProblem for 退回 or a failed check (listed or not). A card is never
// green for a report that is not a clean pass.
type Card struct {
	Task  int64
	Title string
	Body  string
	Plain string
	Gaps  bool
	Level int
	// Kind is "" for an acceptance's result card, design for a need's
	// design waiting for the owner (Version; Manual: approving only makes
	// an instruction; Question: answered on the computer, no buttons).
	Kind     string
	Version  int
	Manual   bool
	Question bool
	// Plan: a design card of a plan (方案这一关): approving it starts the
	// designs, not development.
	Plan bool
	// NoPass: a product card (Kind product) without 通过体验 (the version
	// is not done, or goes past the approved design). Solo: a product card
	// of 一个人干 (passing is agreeing to merge, no tester).
	NoPass bool
	Solo   bool
	// Read: a product card of a read-only answer (17a ⑫): 选做法 (NoPass:
	// none to choose) or, for a research report, 收下; 在电脑上看.
	Read bool
	// File is the file of a 附件未送达 card (Kind resend), from 1.
	File int
	// A result card of the test loop (Kind assess, P2.3.4): the check
	// step it is for (its buttons name it), its variant (Assess*) and,
	// for 需要你决定, how many options get a button (0: none, choose on
	// the computer).
	Step    int64
	Variant int
	Options int
	// A release card (Kind release, P3): the release and its plan digest
	// (its buttons carry the first characters).
	Release int64
	Digest  string
	// Code is the kind of a release card as recorded (notice, live…):
	// marked posted under it.
	Code string
}

// Add adds line to the end of the card, with or without buttons.
func (c *Card) Add(line string) {
	c.Body += "\n" + line
	c.Plain += "\n" + line
}

// The levels of a Card.
const (
	LevelOK      = 0
	LevelCaution = 1
	LevelProblem = 2
)

// cardLevel is the level of a result card for verdict and the report's
// evidence (nil: none could be read).
func cardLevel(verdict string, e *Evidence) int {
	switch {
	case verdict == "退回" || e != nil && e.Failed > 0:
		return LevelProblem
	case verdict != "通过" || e == nil || e.Changed || !e.Table || e.Total == 0 || len(e.Gaps) > 0 || e.Omitted > 0:
		return LevelCaution
	}
	return LevelOK
}

// ProjectName is how the console names project: its workspace's name in
// 「连接」, else the folder's name.
func ProjectName(ctx context.Context, q querier, project string) string {
	var name string
	if err := q.QueryRowContext(ctx, `SELECT w.name FROM workspace w JOIN workspace_root r ON r.workspace_id=w.id
 WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND r.real_path=? ORDER BY w.id LIMIT 1`, project).Scan(&name); err == nil && strings.TrimSpace(name) != "" {
		return name
	}
	return filepath.Base(project)
}

// phoneWork is a task with what its phone cards show.
func phoneWork(ctx context.Context, db *sql.DB, env Env, id int64) (*Work, string, error) {
	w, err := load(ctx, db, id)
	if err != nil {
		return nil, "", err
	}
	var project string
	if err := db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", w.TeamID).Scan(&project); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, "", err
	}
	if env.Folder() == nil {
		if rel, ok := snapshotOf(env.Handoff, w); ok {
			w.Snapshot = filepath.Join(env.Handoff, rel)
		}
		if w.Evidence, err = evidenceOf(ctx, db, w, env.Handoff); err != nil {
			return nil, "", err
		}
	}
	return w, ProjectName(ctx, db, project), nil
}

func versionLine(w *Work) string {
	if w.SourceKind == "need" && w.Step != nil && w.Step.Kind == StepTest {
		n, sum := testOf(w.Step)
		return fmt.Sprintf("成品第 %d 版 %s（体验通过不等于质量通过，不含上线授权）", n, short(sum))
	}
	switch {
	case w.SourceKind == "commit":
		return "本地版本 " + short(w.Version)
	case w.VersionKind == "digest":
		return "送验单摘要 " + short(w.Version)
	}
	return "送验版本 " + short(w.Version)
}

// ResultCard is the card for a task whose report was accepted.
func ResultCard(ctx context.Context, db *sql.DB, env Env, id int64) (Card, error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return Card{}, err
	}
	e := w.Evidence
	c := Card{Task: id, Title: project + " · " + w.Title}
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("%s · %s", Code(w.ID), versionLine(w))
	head := "验收结论：" + verdictOf(w, e)
	if e != nil && e.Note != "" {
		head = e.Note
	}
	if changed := e != nil && e.Changed; changed {
		// Not the accepted file: say so first, keep the conclusion as
		// accepted, and list nothing of what the file says now.
		line("**%s**", changedHead(e))
		line("验收结论：%s（收下报告时记录的）", verdictOf(w, e))
		line("%s", e.Summary())
	} else {
		line("**%s**", head)
	}
	if e != nil && e.Note != "" {
		// The note heads the card; the conclusion stays in sight (退回 or
		// 需要产品决策 is not settled by handing in checks).
		line("验收结论：%s", verdictOf(w, e))
	}
	if e == nil || !e.Changed {
		line("%s", e.Summary())
	}
	if e != nil && !e.Changed && e.Table && len(e.Checks) == 0 {
		line("没有检查项不能算验收通过：请看报告原文，让验收成员补上「检查项与证据」后重新送验。")
	}
	if e != nil && !e.Changed && e.Table && len(e.Checks) > 0 {
		var bar strings.Builder
		for _, ch := range e.Checks {
			switch {
			case ch.Result == Measured:
				bar.WriteString("🟩")
			case ch.Result == Failed:
				bar.WriteString("🟥")
			default:
				bar.WriteString("🟨")
			}
		}
		if e.Omitted > 0 {
			bar.WriteString(fmt.Sprintf("（另有 %d 项没有逐项列出）", e.Omitted))
		}
		line("%s", bar.String())
		for _, group := range []struct {
			label string
			pick  func(Check) bool
		}{
			{"实测通过", func(c Check) bool { return c.Result == Measured }},
			{"失败", func(c Check) bool { return c.Result == Failed }},
			{"需要补验", func(c Check) bool { return gap(c.Result) }},
		} {
			var items []string
			for _, ch := range e.Checks {
				if group.pick(ch) {
					t := ch.Item
					if group.label != "实测通过" && ch.Record != "" {
						t += "（" + ResultNames[ch.Result] + "：" + ch.Record + "）"
					}
					if ch.Manual {
						t += "（手动提交）"
					}
					if ch.Same && gap(ch.Result) {
						t += "（报告里不止一行，不能按名称补验）"
					}
					items = append(items, t)
				}
			}
			if len(items) > 0 {
				line("**%s**：%s", group.label, strings.Join(items, "；"))
			}
		}
	}
	c.Gaps = e != nil && len(e.Open) > 0 // 安排补验 only for what it can take
	c.Level = cardLevel(verdictOf(w, e), e)
	foot := w.Step.Member.Name
	if w.Run != nil {
		if w.Run.Started > 0 && w.Run.Ended > w.Run.Started {
			foot += " · " + minutes(time.Duration(w.Run.Ended-w.Run.Started)*time.Millisecond)
		}
		// This step's use and the whole need's, each in the tool's own
		// unit (Kiro credits; other tools report none).
		unit := map[string]string{"kiro": "credits"}[w.Run.Tool]
		if unit != "" && (w.Run.Credits > 0 || w.Run.Used > 0) {
			foot += " · 这一步用了 " + credits(w.Run.Credits) + " " + unit
			if w.SourceKind == "need" {
				foot += "，整件需求累计 " + credits(w.Run.Used) + " " + unit
			}
		} else if w.Run.Tool != "" && w.Run.Tool != "kiro" {
			foot += " · " + toolName(w.Run.Tool) + " 的用量统计不到"
		}
	}
	line("%s", foot)
	body := b.String()
	// The last line: what to do next, by the buttons there are.
	where := "「AI 团队 → 协作任务 → " + Code(w.ID) + "」"
	if c.Gaps {
		c.Body = body + "点「安排补验」只补缺的这几项，原有结果保留；或回到电脑在" + where + "里处理。"
		c.Plain = body + "要补验缺的这几项，请回到电脑在" + where + "里查看证据、点「安排补验」，原有结果保留。"
	} else if e != nil && e.Changed {
		c.Body = body + "回到电脑在" + where + "里核对报告。"
		c.Plain = c.Body
	} else {
		c.Body = body + "回到电脑在" + where + "里看完整报告。"
		c.Plain = c.Body
	}
	return c, nil
}

// changedHead is the headline of a report changed or gone after it was
// accepted.
func changedHead(e *Evidence) string {
	if e.Missing {
		return "报告文件在收下后被删掉或读不到了，需要核对"
	}
	return "报告文件在收下后被改过，需要核对"
}

func verdictOf(w *Work, e *Evidence) string {
	if e != nil && e.Verdict != "" {
		return e.Verdict
	}
	if v, ok := strings.CutPrefix(w.Reason, "验收结论："); ok {
		if i := strings.Index(v, "（"); i > 0 {
			v = v[:i]
		}
		return v
	}
	return "见报告"
}

func minutes(d time.Duration) string {
	if d < time.Minute {
		return "不到 1 分钟"
	}
	return fmt.Sprintf("%d 分钟", int(d.Minutes()+0.5))
}

// PhoneAction answers a result card's button (a PhoneOption) for task id:
// the reply's title and text, and whether the reply offers the steps and
// 稍后处理 (after 安排补验). request makes a repeated tap one event.
func PhoneAction(ctx context.Context, db *sql.DB, env Env, id int64, option, request string) (title, text string, more bool, err error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return "", "", false, err
	}
	e := w.Evidence
	title = project + " · " + w.Title
	if word, ok := strings.CutPrefix(option, "w-"); ok {
		_, text, err = DoWord(ctx, db, env, id, word, request, "")
		return title, text, false, err
	}
	if IsReleaseOption(option) {
		if w.SourceKind != "need" {
			return "", "", false, Invalid("无法识别这项操作。")
		}
		title, text, err = releasePhone(ctx, db, env, w, project+" / "+Code(w.ID), option, request)
		return title, text, false, err
	}
	if assessOptionRE.MatchString(option) || ruleOptionRE.MatchString(option) {
		if w.SourceKind != "need" {
			return "", "", false, Invalid("无法识别这项操作。")
		}
		title, text, _, err = loopPhone(ctx, db, env, w, project+" / "+Code(w.ID)+" · "+w.Title, option, request)
		return title, text, false, err
	}
	if v, file, ok := ParseResendOption(option); ok {
		if w.SourceKind != "need" {
			return "", "", false, Invalid("无法识别这项操作。")
		}
		title, text, err = productResend(ctx, db, env, w, project+" / "+Code(w.ID)+" · "+w.Title, v, file, request)
		return title, text, false, err
	}
	if o, v, ok := ParseDesignOption(option); ok {
		if w.SourceKind != "need" {
			return "", "", false, Invalid("无法识别这项操作。")
		}
		title, text, err = needPhone(ctx, db, env, w, project+" / "+Code(w.ID)+" · "+w.Title, o, v, request)
		return title, text, false, err
	}
	where := "回到电脑后打开 AgentRelay 控制台，在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里"
	if e != nil && e.Changed {
		// Not the accepted file: nothing to supplement; the evidence is
		// what the file says now, named as such.
		if option != PhoneEvidence {
			return title, Code(w.ID) + " 的" + changedHead(e) + "，不能补验。" + where + "核对报告。", false, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "**%s**\n%s · %s · 验收结论：%s（收下报告时记录的）\n%s", changedHead(e), Code(w.ID), versionLine(w), verdictOf(w, e), e.Summary())
		if len(e.Checks) > 0 {
			b.WriteString("\n现在文件里的检查项（不是验收结果）：")
			for _, c := range e.Checks {
				fmt.Fprintf(&b, "\n%s %s", ResultNames[c.Result], c.Item)
			}
		}
		if e.Path != "" {
			b.WriteString("\n" + where + "看报告原文。")
		}
		return title, b.String(), false, nil
	}
	if e == nil || !e.Table {
		return title, Code(w.ID) + " 的报告里没有逐项证据。" + where + "看报告原文。", false, nil
	}
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	switch option {
	case PhoneEvidence:
		line("%s · %s · 验收结论：%s", Code(w.ID), versionLine(w), verdictOf(w, e))
		line("%s", e.Summary())
		for _, c := range e.Checks {
			t := "**" + ResultNames[c.Result] + "** " + c.Item
			if c.Record != "" {
				t += "：" + c.Record
			}
			if c.Manual {
				t += "（手动提交）"
			}
			line("%s", t)
		}
		line("%s看报告原文。", where)
		return title, strings.TrimRight(b.String(), "\n"), false, nil
	case PhoneSupplement, PhoneSteps:
		if w.State != "pending" || len(e.Open) == 0 {
			t := Code(w.ID) + " 现在没有要补验的检查项（" + stateNames[w.State] + "）。"
			if w.State == "pending" && len(e.Ambiguous) > 0 {
				t = Code(w.ID) + " 缺的检查项「" + strings.Join(e.Ambiguous, "」「") + "」在报告里不止一行，分不清是哪一行，不能按名称补验；请让验收成员改成不同的名字后重新送验。"
			}
			return title, t + where + "看最新结果。", false, nil
		}
		if option == PhoneSupplement {
			line("**只补验**：%s", strings.Join(e.Open, "、"))
			line("原有 %d 项检查结果保留。请用同一版本（%s）核对。", e.Tested, versionLine(w))
			for _, c := range e.Checks {
				if gap(c.Result) && !c.Same && c.Record != "" {
					line("· %s：%s", c.Item, c.Record)
				}
			}
			if len(e.Ambiguous) > 0 {
				line("「%s」在报告里不止一行，不能按名称补验。", strings.Join(e.Ambiguous, "」「"))
			}
			line("本次不调用 AI，你提交的证据会标为手动提交；补验只记入证据，不代表批准上线。")
			text = strings.TrimRight(b.String(), "\n")
			if err := phoneEvent(ctx, db, env, w, request, "你在手机上安排了补验："+strings.Join(e.Open, "、")+"。本次不调用 AI，等你手动提交证据。"); err != nil {
				return "", "", false, err
			}
			return title, text, true, nil
		}
		line("**验证步骤**")
		n := 1
		for _, c := range e.Checks {
			if gap(c.Result) && !c.Same {
				t := fmt.Sprintf("%d. 手动核对「%s」", n, c.Item)
				if c.Record != "" {
					t += "（报告里写的：" + c.Record + "）"
				}
				line("%s", t+"。")
				n++
			}
		}
		line("这个版本的副本、报告和样例，%s看。", where)
		line("%s点「安排补验」，选结果、写明看到了什么，可以附截图。", where)
		return title, strings.TrimRight(b.String(), "\n"), false, nil
	case PhoneLater:
		return title, "好的，" + Code(w.ID) + " 的补验先放着，原有结果都保留。" + where + "随时可以补。", false, nil
	}
	return "", "", false, Invalid("无法识别这项操作。")
}

// phoneEvent records a phone action once (by request).
func phoneEvent(ctx context.Context, db *sql.DB, env Env, w *Work, request, text string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, ok, err := requested(ctx, tx, request); ok || err != nil {
		return err
	}
	var attempt int64
	if w.Step.Attempt != nil {
		attempt = w.Step.Attempt.ID
	}
	if err := event(ctx, tx, w.ID, w.Step.ID, attempt, "supplement", request, text, env.now()); err != nil {
		return err
	}
	return tx.Commit()
}
