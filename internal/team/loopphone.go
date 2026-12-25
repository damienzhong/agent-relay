package team

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"agentrelay/internal/redact"
)

// The phone's side of the test loop (P2.3.4 05A–D): one result card per
// check step the need stops at, of four kinds, with the same records as
// the console. Every button names the step it was posted for: on an old
// card it moves nothing and points at the latest version. A card carries
// no path on this Mac; the evidence behind 看证据 goes only to the owner's
// verified private chat (the recipient check of P2.3.3). DingTalk shows
// the card as text that says to go back to the computer. Nothing here
// calls an AI.

// Variants of a result card.
const (
	AssessFixed   = 0 // 问题已修复
	AssessDecide  = 1 // 需要你决定
	AssessMissing = 2 // 建议暂缓 · 需要补验
	AssessHold    = 3 // 暂缓上线 · 建议转给研发
	AssessRelease = 4 // 建议上线
)

// Phone options of a result card: assess-v<step> (看证据 / 查看评估),
// supp-v<step> (安排补验), todev-v<step> (交给研发处理) and
// rule-v<step>-o<n> (choose option n of the step's one 需要决定 problem).
var (
	assessOptionRE = regexp.MustCompile(`^(assess|supp|todev)-v([1-9][0-9]{0,8})$`)
	ruleOptionRE   = regexp.MustCompile(`^rule-v([1-9][0-9]{0,8})-o([1-4])$`)
)

// AssessOption is the option of a result card's button for step.
func AssessOption(o string, step int64) string { return o + "-v" + strconv.FormatInt(step, 10) }

// RuleOption is the option choosing option n (from 1) on step's card.
func RuleOption(step int64, n int) string { return fmt.Sprintf("rule-v%d-o%d", step, n) }

// AssessCard is the result card of a need whose test loop waits for the
// owner (nil card, ok false, when it does not).
func AssessCard(ctx context.Context, db *sql.DB, env Env, id int64) (Card, bool, error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return Card{}, false, err
	}
	a, err := Assess(ctx, db, w, env.Handoff)
	if err != nil || a == nil || a.Verdict == "" {
		return Card{}, false, err
	}
	c := Card{Task: id, Kind: "assess", Step: a.Step, Title: project + " / " + Code(id) + " · " + a.TargetName}
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	switch {
	case a.Verdict == "release":
		c.Variant = AssessRelease
		line("**建议上线** · %s", w.Title)
		line("%s", a.Head)
		line("**评估版本**：%s · %s", a.TargetName, short(a.Target))
		if n := countFixed(a); n > 0 {
			line("**修复记录**：%d 轮修复已通过复验", n)
		}
		line("**未覆盖**：%s", strings.Join(a.Uncovered, "、"))
		line("尚未合并或发布。发布需要你另行授权。")
	case a.Label == "等你决定":
		c.Variant = AssessDecide
		is := firstOpenDecide(a)
		line("**需要你决定** · %s", w.Title)
		line("**%s**", is.Title)
		line("团队已暂停相关修改，其他检查继续。")
		for i, o := range is.Options {
			t := fmt.Sprintf("选项 %d：%s", i+1, o.Label)
			if o.Recommended {
				t += "（推荐）"
			}
			if o.Desc != "" {
				t += "，" + o.Desc
			}
			line("%s", t)
		}
		if is.Advice != "" {
			line("**质量成员的建议**：%s", is.Advice)
		}
		line("决定前保持原权限。你的选择只写进验收要求，确认后交研发，修改后须独立复核。")
		if oneDecide(a) {
			c.Options = len(is.Options)
		}
	case lastRoundFixed(a):
		c.Variant = AssessFixed
		r := a.Rounds[len(a.Rounds)-1]
		line("**问题已修复** · %s", w.Title)
		line("**调整内容**：%s → %s", a.ExperiencedName, a.TargetName)
		if len(r.Summary) > 0 {
			line("%s", strings.Join(r.Summary, "；"))
		}
		who := "独立复验"
		if r.Self {
			who = "修复者自测"
		}
		line("**%s**：通过 · %s", who, r.Reviewer)
		if len(a.Missing) > 0 {
			line("**仍待实测**：%s", strings.Join(a.Missing, "、"))
		}
		if len(a.Blockers) > 0 {
			line("**还有阻塞**：%s", strings.Join(a.Blockers, "；"))
		}
		line("只关闭了修好的问题，其他检查继续。")
	case a.Verdict == "decide":
		c.Variant = AssessMissing
		line("**建议暂缓 · 需要补验** · %s", w.Title)
		line("%d 项实测通过，还缺 %d 项：%s", a.Measured, len(a.Missing), strings.Join(a.Missing, "、"))
		line("模拟结果不计入通过项。补验只用隔离测试账号，不访问正式数据。")
	default:
		c.Variant = AssessHold
		line("**暂缓上线 · 建议转给研发** · %s", w.Title)
		line("%s", a.Head)
		if a.Stop != nil && !a.Stop.Held {
			line("**修复轮次**：已用 %d 轮 / 上限 %d 轮", len(a.Rounds), a.MaxRounds)
		}
		line("每一轮的失败证据和修复副本都保留着。")
	}
	line("%s", flowLine(w))
	body := strings.TrimRight(b.String(), "\n")
	if redact.Screen(body) != body {
		body = fmt.Sprintf("**%s**\n这一版的报告里有像密钥的敏感内容，没有把详情发到手机。回到电脑在「AI 团队 → 协作任务 → %s」里看。", a.Label, Code(id))
		c.Options = 0
	}
	c.Body = body
	c.Plain = body + "\n钉钉上没有按钮：回到电脑在「AI 团队 → 协作任务 → " + Code(id) + "」里处理。"
	return c, true, nil
}

func lastRoundFixed(a *Assessment) bool {
	if len(a.Rounds) == 0 {
		return false
	}
	r := a.Rounds[len(a.Rounds)-1]
	return r.Recheck == a.Step && r.Passed
}

func countFixed(a *Assessment) int {
	n := 0
	for _, r := range a.Rounds {
		if r.Passed {
			n++
		}
	}
	return n
}

func firstOpenDecide(a *Assessment) Issue {
	for _, is := range a.Issues {
		if is.Kind == "decide" && is.Choice == "" {
			return is
		}
	}
	return Issue{}
}

func oneDecide(a *Assessment) bool {
	n := 0
	for _, is := range a.Issues {
		if is.Kind == "decide" && is.Choice == "" {
			n++
		}
	}
	return n == 1
}

// loopPhone answers a result card's button.
func loopPhone(ctx context.Context, db *sql.DB, env Env, w *Work, title, option, request string) (string, string, bool, error) {
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里"
	var kind string
	var step int64
	var pick int
	if m := assessOptionRE.FindStringSubmatch(option); m != nil {
		kind = m[1]
		step, _ = strconv.ParseInt(m[2], 10, 64)
	} else if m := ruleOptionRE.FindStringSubmatch(option); m != nil {
		kind = "rule"
		step, _ = strconv.ParseInt(m[1], 10, 64)
		pick, _ = strconv.Atoi(m[2])
	} else {
		return "", "", false, nil
	}
	a, err := Assess(ctx, db, w, env.Handoff)
	if err != nil {
		return "", "", true, err
	}
	if a == nil || a.Step != step || (w.State != "pending" && w.State != "unclear") {
		latest := "最新版本"
		if a != nil && a.TargetName != "" {
			latest = a.TargetName
		}
		return title, "**结果已更新**\n这张卡片对应的那一步已经有了新进展，这次没有推进。" + where + "看" + latest + "。", true, nil
	}
	req := "phone-" + digest([]byte(request))[:40]
	switch kind {
	case "assess":
		if env.Phone == nil {
			why := env.PhoneWhy
			if why == "" {
				why = "确认不了收件人"
			}
			return title, "**" + a.Label + "**\n" + a.Head + "\n证据只发到已验证的绑定私聊，这次没有发送：" + why + "。" + where + "看。", true, nil
		}
		var b strings.Builder
		fmt.Fprintf(&b, "**%s** · %s\n%s\n", a.Label, a.TargetName, a.Reason)
		for _, c := range a.Checks {
			r := ResultNames[c.Result]
			if c.Manual {
				r += "（手动提交）"
			}
			if c.Self {
				r += "（修复者自测）"
			}
			if c.Waiting {
				r = "需要补验"
			}
			fmt.Fprintf(&b, "%s %s\n", r, c.Item)
		}
		if len(a.Diff) > 0 {
			fmt.Fprintf(&b, "**和体验版的差别**：%d 个文件\n", len(a.Diff))
		}
		b.WriteString("这只是评估，没有合并或发布。" + where + "看完整报告。")
		t := b.String()
		if redact.Screen(t) != t {
			t = "报告里有像密钥的敏感内容，没有发到手机。" + where + "看。"
		}
		return title, t, true, nil
	case "supp":
		r, err := ActLoop(ctx, db, env, 0, LoopAct{Task: w.ID, Step: step, Kind: "supplement", Request: req, Channel: "phone"})
		if err != nil {
			return "", "", true, err
		}
		return title, r.Text + "\n要自己提交实测证据，" + where + "填写；证据会标为手动来源，不会自动判为通过。", true, nil
	case "todev":
		r, err := ActLoop(ctx, db, env, 0, LoopAct{Task: w.ID, Step: step, Kind: "handoff", Request: req, Channel: "phone"})
		if err != nil {
			return "", "", true, err
		}
		return title, r.Text, true, nil
	case "rule":
		var only *Issue
		n := 0
		for i := range a.Issues {
			if is := a.Issues[i]; is.Kind == "decide" && is.Choice == "" {
				n++
				only = &a.Issues[i]
			}
		}
		if n != 1 || only == nil || pick > len(only.Options) {
			if n == 0 {
				return title, "这个问题已经决定过了，这次没有再记。" + where + "看。", true, nil
			}
			return title, "有不止一个问题要你决定，为了不选错，请" + where + "逐个选择。", true, nil
		}
		r, err := DecideIssue(ctx, db, env, 0, Choose{Task: w.ID, Issue: only.ID, Option: only.Options[pick-1].Label, Request: req, Channel: "phone"})
		if err != nil {
			return "", "", true, err
		}
		return title, r.Text, true, nil
	}
	return "", "", false, nil
}

// Cards waiting to be posted (team_card): a card of a step is recorded
// before it is posted and marked after, so a restart in between posts it
// once more, and only while the need still waits on that step.

// CardPending records that step's card of kind is about to be posted.
func CardPending(ctx context.Context, db *sql.DB, task, step int64, kind string, at int64) error {
	_, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO team_card(task_id,step_id,kind,at) VALUES(?,?,?,?)", task, step, kind, at)
	return err
}

// CardPosted records that step's card of kind was posted.
func CardPosted(ctx context.Context, db *sql.DB, step int64, kind string) error {
	_, err := db.ExecContext(ctx, "UPDATE team_card SET sent=1 WHERE step_id=? AND kind=?", step, kind)
	return err
}

// CardWasPosted reports whether step's card of kind was posted.
func CardWasPosted(ctx context.Context, db *sql.DB, step int64, kind string) bool {
	var sent bool
	_ = db.QueryRowContext(ctx, "SELECT sent FROM team_card WHERE step_id=? AND kind=?", step, kind).Scan(&sent)
	return sent
}

// UnpostedCard is a card recorded but not posted, for a need that still
// waits on its step.
type UnpostedCard struct {
	Task, Team, Step int64
	Kind             string
}

// UnpostedCards are the cards to post again after a restart: recorded, not
// posted, for the step the need still waits on (an older step's card is
// not posted: the need moved on).
func UnpostedCards(ctx context.Context, db *sql.DB) ([]UnpostedCard, error) {
	rows, err := db.QueryContext(ctx, `SELECT c.task_id,t.team_id,c.step_id,c.kind FROM team_card c JOIN team_task t ON t.id=c.task_id
 WHERE c.sent=0 AND t.state IN ('pending','unclear') AND c.step_id=(SELECT MAX(id) FROM team_step WHERE task_id=c.task_id) ORDER BY c.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []UnpostedCard
	for rows.Next() {
		var c UnpostedCard
		if err := rows.Scan(&c.Task, &c.Team, &c.Step, &c.Kind); err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

// LoopOption reports whether o is a result card's option that may start a
// step (安排补验, 交给研发处理, a choice): the runner is woken after it.
func LoopOption(o string) bool {
	return ruleOptionRE.MatchString(o) || strings.HasPrefix(o, "supp-v") || strings.HasPrefix(o, "todev-v")
}

// EvidenceOption reports whether o is 看证据 of a result card: its answer
// carries evidence, so it goes only to the verified private chat.
func EvidenceOption(o string) bool {
	return strings.HasPrefix(o, "assess-v") && assessOptionRE.MatchString(o)
}
