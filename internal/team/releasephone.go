package team

import (
	"context"
	"database/sql"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/redact"
)

// The phone's side of a release (P3 05A–C, 06A–C). A private chat card
// only notifies and opens the plan: 查看发布计划 (or 查看回滚方案) posts a
// confirm card that says the actions and their consequences, the plan's
// code and how long it is valid; its buttons carry the plan's code and
// the first characters of its digest. A tap approves only from the
// owner's verified private chat (env.Phone, confirmed for that tap by the
// caller) and only the plan as it is: an old card, the other end first,
// a repeated or replayed tap move nothing. DingTalk cards are text that
// say to go back to the computer. No card carries a path on this Mac.

// Variants of a release card.
const (
	RelNotice   = 0 // 等待你批准发布
	RelConfirm  = 1 // 确认发布
	RelLive     = 2 // 上线验证通过
	RelFault    = 3 // 线上异常 · 建议回滚
	RelRollback = 4 // 确认回滚
	RelRolled   = 5 // 应用已回滚
	RelOther    = 6 // 已失效、待核对、人工接管、发布失败、已暂停
)

var releaseOptionRE = regexp.MustCompile(`^rel(view|ok|no|rb|man)-v([1-9][0-9]{0,8})(?:-([0-9a-f]{7}))?$`)

// ReleaseOption is a release card's option for release id (digest: the
// plan's, for ok, no and man).
func ReleaseOption(kind string, id int64, digest string) string {
	o := "rel" + kind + "-v" + strconv.FormatInt(id, 10)
	if digest != "" {
		o += "-" + digest[:7]
	}
	return o
}

// IsReleaseOption reports whether o is a release card's option.
func IsReleaseOption(o string) bool { return releaseOptionRE.MatchString(o) }

// ReleaseWakes reports whether o may start a step (the runner is woken).
func ReleaseWakes(o string) bool { return strings.HasPrefix(o, "relok-") }

// ReleaseCard is the phone card of release id: the notice for a plan, the
// confirm card (confirm true), or the card of where it stands.
func ReleaseCard(ctx context.Context, db *sql.DB, env Env, id int64, confirm bool) (Card, error) {
	r, err := releaseByID(ctx, db, id)
	if err != nil {
		return Card{}, err
	}
	w, project, err := phoneWork(ctx, db, env, r.Task)
	if err != nil {
		return Card{}, err
	}
	c := Card{Task: r.Task, Kind: "release", Release: r.ID, Digest: r.Digest, Title: project + " / " + Code(r.Task) + " / " + r.Code}
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	until := time.UnixMilli(r.Expires).Format("15:04")
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(r.Task) + "」里"
	envWord := r.Env
	if r.Plan.Impact != "" {
		envWord += " · " + r.Plan.Impact
	}
	switch {
	case r.Kind == "release" && r.State == "plan" && !confirm:
		c.Variant = RelNotice
		line("**等待你批准发布** · %s", w.Title)
		name := "这一版"
		if a, err := Assess(ctx, db, w, env.Handoff); err == nil && a != nil && a.TargetName != "" {
			name = a.TargetName
		}
		line("%s 已通过上线评估。上线后：%s。", name, r.Plan.Impact)
		line("**环境**：%s", envWord)
		if len(r.Plan.Offered) > 0 {
			line("**操作**：合进 main%s；%s", tagWords(r.Plan), offeredLine(r.Plan))
		} else {
			line("**应用版本**：%s → %s", r.Plan.Live, r.Plan.Build)
			line("**操作**：合并、部署、%s", r.Plan.Verify)
		}
		line("**%s 前有效**。查看计划不会发布；回滚需另行确认。", until)
	case r.State == "plan" && confirm && r.Kind == "release":
		c.Variant = RelConfirm
		line("**发布「%s」？** · %s", w.Title, r.Code)
		line("**%s**：%s → %s", envWord, r.Plan.Live, r.Plan.Build)
		switch {
		case r.Plan.mergeOnly():
			line("**合进 main%s**：仅将 %s 合并到主分支。这次不打包、不部署，线上版本不变。", tagWords(r.Plan), short(r.Plan.Commit))
			line("**打包和部署**：%s。要改勾选%s改。", offeredLine(r.Plan), where)
		case len(r.Plan.Offered) > 0:
			line("**合进 main%s**：仅将 %s 合并到主分支。", tagWords(r.Plan), short(r.Plan.Commit))
			line("**打包和部署**：%s。要改勾选%s改。", offeredLine(r.Plan), where)
			line("**验证**：%s。异常时暂停并通知你。", r.Plan.Verify)
		default:
			line("**合并并部署**：仅将 %s 合并到主分支，部署已核对的 %s。", short(r.Plan.Commit), r.Plan.Build)
			line("**验证**：%s。异常时暂停并通知你。", r.Plan.Verify)
		}
		line("**回滚需另行授权**：%s。", r.Plan.Recover)
		line("项目主人 · 限本次 · %s 前有效。版本、环境或执行条件变化时停止。", until)
	case r.Kind == "rollback" && (r.State == "plan" || r.State == "blocked"):
		c.Variant = RelRollback
		line("**恢复上一个应用版本？** · %s", r.Code)
		line("**%s**：%s → %s", envWord, r.Plan.Live, r.Plan.Previous)
		line("**恢复应用**：只恢复应用版本。")
		line("**保留数据与代码**：不恢复数据库、不撤销主分支合并、不自动重新上线。")
		line("**验证**：%s。失败时通知你接管。", r.Plan.Verify)
		if r.State == "blocked" {
			c.NoPass = true
			line("**不能自动回滚**：%s", r.Reason)
		} else {
			line("项目主人 · 限本次 · %s 前有效。", until)
		}
	case r.State == "live" && r.Plan.mergeOnly():
		c.Variant = RelLive
		line("**已合进 main** · %s", w.Title)
		line("%s 已合进主分支%s。这次没有打包或部署，线上版本没变。", short(r.Plan.Commit), tagWords(r.Plan))
		if r.Channel == "auto" {
			line("「发布前要我看」关着，这是 AgentRelay 自动做的。要打包或部署，回电脑在需求页再发起一次。")
		}
		line("本次发布已完成，授权已用完，记录已归档。")
	case r.State == "live":
		c.Variant = RelLive
		line("**上线验证通过** · %s", w.Title)
		line("**线上版本**：%s", r.Plan.Build)
		for _, ck := range r.Checks {
			line("%s：%s", ck.Name, ck.Actual)
		}
		if r.Window != "" {
			line("**验证时间**：%s", r.Window)
		}
		line("本次发布已完成，授权已用完，记录已归档。")
	case r.State == "verify_failed":
		c.Variant = RelFault
		line("**线上异常 · 建议回滚** · %s", w.Title)
		for _, ck := range r.Checks {
			if !ck.Pass {
				line("%s：%s", ck.Name, ck.Actual)
			}
		}
		line("**当前版本**：%s · %s", r.Env, r.Plan.Build)
		line("**已经生效**：%s", strings.Join(r.Done, "、"))
		line("已暂停，尚未回滚。查看方案不会执行回滚。")
	case r.State == "rolled_back" && r.Kind == "rollback":
		c.Variant = RelRolled
		line("**应用已回滚** · %s", w.Title)
		line("**线上版本**：%s", r.Plan.Previous)
		for _, ck := range r.Checks {
			line("%s：%s", ck.Name, ck.Actual)
		}
		line("**保留内容**：已保存数据、主分支合并。仍需排查用户影响。")
		line("重新发布需要你再次授权。")
	default:
		c.Variant = RelOther
		line("**%s %s** · %s", r.Code, r.Label, w.Title)
		line("%s", r.Reason)
		if len(r.Done) > 0 && r.ApprovedAt > 0 {
			line("**已经生效**：%s", strings.Join(r.Done, "、"))
		}
		line("%s处理。", where)
	}
	body := strings.TrimRight(b.String(), "\n")
	body = redactPaths(body)
	if redact.Screen(body) != body {
		body = fmt.Sprintf("**%s %s**\n内容里有像密钥的敏感信息，没有发到手机。%s查看。", r.Code, r.Label, where)
	}
	c.Body = body
	c.Plain = body + "\n钉钉上没有按钮：" + where + "处理。"
	return c, nil
}

// releasePhone answers a release card's button.
func releasePhone(ctx context.Context, db *sql.DB, env Env, w *Work, title, option, request string) (string, string, error) {
	m := releaseOptionRE.FindStringSubmatch(option)
	if m == nil {
		return "", "", Invalid("无法识别这项操作。")
	}
	kind, d7 := m[1], m[3]
	id, _ := strconv.ParseInt(m[2], 10, 64)
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里"
	r, err := releaseByID(ctx, db, id)
	if err != nil || r.Task != w.ID {
		return title, "找不到这份计划了。" + where + "看。", nil
	}
	title = strings.SplitN(title, " / ", 2)[0] + " / " + Code(w.ID) + " / " + r.Code
	owner := env.Phone != nil
	req := "phone-" + digest([]byte(request))[:40]
	notOwner := "核对不了你是项目主人（只认已验证的绑定本人私聊），这次没有生效。" + where + "处理。"
	switch kind {
	case "view":
		if (r.State == "plan" || r.State == "blocked") && owner && env.Post != nil {
			c, err := ReleaseCard(ctx, db, env, r.ID, true)
			if err != nil {
				return "", "", err
			}
			env.Post(ctx, c)
			return title, "已发来 " + r.Code + " 的确认卡。查看计划不会执行任何动作。", nil
		}
		if r.State == "plan" && !owner {
			return title, notOwner, nil
		}
		c, err := ReleaseCard(ctx, db, env, r.ID, false)
		if err != nil {
			return "", "", err
		}
		return title, c.Body, nil
	case "ok", "no", "man":
		if !owner {
			return title, notOwner, nil
		}
		if d7 == "" || !strings.HasPrefix(r.Digest, d7) {
			return title, r.Code + " 的计划已经变了，这张卡上的按钮已失效，没有执行。" + where + "看最新计划。", nil
		}
		switch kind {
		case "ok":
			d, err := ApproveRelease(ctx, db, env, 0, Approve{Release: r.ID, Digest: r.Digest, Request: req, Owner: true, Channel: "phone"})
			if err != nil {
				return "", "", err
			}
			if d.Done {
				return title, d.Text + "\n进度会发到这个私聊，也可以在控制台查看。", nil
			}
			return title, d.Text, nil
		case "no":
			d, err := CancelRelease(ctx, db, env, 0, r.ID, req)
			return title, d.Text, err
		default:
			d, err := ActRelease(ctx, db, env, 0, ReleaseAct{Release: r.ID, Kind: "manual", Request: req, Owner: true, Channel: "phone"})
			return title, d.Text, err
		}
	case "rb":
		if !owner {
			return title, notOwner, nil
		}
		d, err := ActRelease(ctx, db, env, 0, ReleaseAct{Release: r.ID, Kind: "rollback", Request: req, Owner: true, Channel: "phone"})
		if err != nil {
			return "", "", err
		}
		var rb int64
		if db.QueryRowContext(ctx, "SELECT id FROM team_release WHERE parent=? ORDER BY id DESC LIMIT 1", r.ID).Scan(&rb) == nil && env.Post != nil {
			c, err := ReleaseCard(ctx, db, env, rb, true)
			if err == nil {
				env.Post(ctx, c)
			}
		}
		return title, d.Text + "\n查看方案不会执行回滚。", nil
	}
	return "", "", Invalid("无法识别这项操作。")
}

// Release cards to post (team_release_card): recorded before posting, so
// a notice that did not go out is posted again after a restart, and only
// the notice: nothing is run again.

// ReleaseCardPending records that release id's card of kind is about to be
// posted; false when it was recorded before (posted or not).
func ReleaseCardPending(ctx context.Context, db *sql.DB, id int64, kind string, at int64) bool {
	r, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO team_release_card(release_id,kind,at) VALUES(?,?,?)", id, kind, at)
	if err != nil {
		return false
	}
	n, _ := r.RowsAffected()
	return n == 1
}

// ReleaseCardPosted records that release id's card of kind was posted.
func ReleaseCardPosted(ctx context.Context, db *sql.DB, id int64, kind string) {
	_, _ = db.ExecContext(ctx, "UPDATE team_release_card SET sent=1 WHERE release_id=? AND kind=?", id, kind)
}

// UnpostedReleaseCards are the release cards recorded and not posted.
func UnpostedReleaseCards(ctx context.Context, db *sql.DB) (map[int64][]string, error) {
	rows, err := db.QueryContext(ctx, "SELECT release_id,kind FROM team_release_card WHERE sent=0 ORDER BY id")
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64][]string{}
	for rows.Next() {
		var id int64
		var k string
		if err := rows.Scan(&id, &k); err != nil {
			return nil, err
		}
		out[id] = append(out[id], k)
	}
	return out, rows.Err()
}

// ReleaseCardKind is the kind of card a release's state calls for ("":
// none), keyed so that each state's card is posted once.
func ReleaseCardKind(r *Release) string {
	switch r.State {
	case "plan":
		if r.Kind == "release" {
			return "notice"
		}
		return ""
	case "live", "verify_failed", "rolled_back", "void", "unclear", "manual", "failed", "paused", "blocked", "reconfirm":
		return r.State
	}
	return ""
}

// ReleaseOfTask is a release of task by id (nil when not this task's).
func ReleaseOfTask(ctx context.Context, q querier, task, id int64) *Release {
	r, err := releaseByID(ctx, q, id)
	if err != nil || r.Task != task {
		return nil
	}
	return r
}

// offeredLine is the offered items with the ticked ones marked: ✓ 打鸿蒙包、
// ✓ 部署服务端、不打 APK.
func offeredLine(p ReleasePlan) string {
	on := map[string]bool{}
	for _, id := range p.Items {
		on[id] = true
	}
	var parts []string
	for _, it := range p.Offered {
		if on[it.ID] {
			parts = append(parts, "✓ "+it.Name)
		} else {
			parts = append(parts, "不做："+it.Name)
		}
	}
	return strings.Join(parts, "、")
}
