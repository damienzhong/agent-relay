package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

// The phone's side of a need (P2.3.2): the design review card (请审核设计稿)
// with 查看设计稿, 提出修改 and 批准设计并开发 (批准并生成指令 when the team
// wants it seen in the IDE), and the same decision as the console's. A
// button names its design version: tapped on an old card it changes
// nothing and points at the latest version.

// Phone options of a design card, with the version: design-v2, approve-v2.
const (
	PhoneDesign  = "design"
	PhoneRevise  = "revise"
	PhoneApprove = "approve"
)

// Phone options of a product card (P2.3.3), with the product version:
// preview-v1, feedback-v1, pass-v1.
const (
	PhonePreview  = "preview"
	PhoneFeedback = "feedback"
	PhonePass     = "pass"
	// PhonePick is 选做法 on a read-only answer's card (17a ⑫): the
	// butler's ask with its ways is posted.
	PhonePick = "pick"
)

var designOptionRE = regexp.MustCompile(`^(design|revise|approve|preview|feedback|pass|pick)-v([1-9][0-9]{0,2})$`)

// DesignOption is the option of a design card's button for version.
func DesignOption(option string, version int) string { return option + "-v" + strconv.Itoa(version) }

// ParseDesignOption reads a design card's option (ok false when it is not
// one).
func ParseDesignOption(o string) (string, int, bool) {
	m := designOptionRE.FindStringSubmatch(o)
	if m == nil {
		return "", 0, false
	}
	n, _ := strconv.Atoi(m[2])
	return m[1], n, true
}

// DesignCard is the card of a need's design version waiting for the
// owner: the version, what changed, the screens, who develops it and how,
// and what approving does. A question first (需要你决定) is answered on the
// computer: the card says so and has no buttons.
func DesignCard(ctx context.Context, db *sql.DB, env Env, id int64) (Card, error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return Card{}, err
	}
	designs, err := designsOf(ctx, db, w, env.Handoff)
	if err != nil || len(designs) == 0 {
		return Card{}, fmt.Errorf("team: no design of %s: %v", Code(id), err)
	}
	d := designs[len(designs)-1]
	c := Card{Task: id, Kind: "design", Version: d.Version, Title: project + " / " + Code(id) + " · " + w.Title}
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(id) + "」里"
	if d.Kind == "question" {
		c.Question = true
		line("**有问题等你决定 · 第 %d 版**", d.Version)
		for _, q := range d.Questions {
			opts := []string{}
			for _, o := range q.Options {
				t := o.Label
				if o.Recommended {
					t += "（推荐）"
				}
				opts = append(opts, t)
			}
			line("%s：%s", q.Q, strings.Join(opts, " / "))
		}
		line("%s回答，产品成员接着出设计稿。等你回答期间不调用模型。", where)
		c.Body = strings.TrimRight(b.String(), "\n")
		c.Plain = c.Body
		return c, nil
	}
	if d.Kind == "plan" {
		c.Plan = true
		line("**第 %d 版产品方案**", d.Version)
		if d.Changes != "" {
			line("%s", strings.ReplaceAll(d.Changes, "\n", "；"))
		}
		for _, sec := range []struct {
			name  string
			items []string
		}{{"做什么", d.Points}, {"不做什么", d.Excludes}, {"交互流程", d.Flow}} {
			if len(sec.items) > 0 {
				line("**%s**：%s", sec.name, strings.Join(sec.items, "；"))
			}
		}
		line("批准后产品成员按这个方案画设计稿，研发还不会开始。细看%s打开方案报告。", where)
		c.Plain = strings.TrimRight(b.String(), "\n") + fmt.Sprintf("\n仅限第 %d 版。\n这个渠道用不了按钮：%s看方案、提出修改或批准。", d.Version, where)
		line("仅限第 %d 版。", d.Version)
		c.Body = strings.TrimRight(b.String(), "\n")
		return c, nil
	}
	line("**第 %d 版设计稿**", d.Version)
	switch {
	case d.Changes != "":
		line("%s", strings.ReplaceAll(d.Changes, "\n", "；"))
	case len(d.Points) > 0:
		line("%s", strings.Join(d.Points, "；"))
	}
	if len(d.Screens) > 0 {
		names := []string{}
		for _, s := range d.Screens {
			names = append(names, s.Name)
		}
		line("**设计稿**：%d 张（%s）", len(d.Screens), strings.Join(names, "、"))
	}
	manual := false
	dev, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "dev")
	if err != nil {
		return Card{}, err
	}
	var visible bool
	_ = db.QueryRowContext(ctx, "SELECT ide_visible FROM ai_team WHERE id=?", w.TeamID).Scan(&visible)
	manual = visible || w.Mode == "manual"
	if dev != nil {
		line("**%s** · %s · %s", dev.Name, Assistant(dev.Tool, dev.Model), dev.ModelText())
		if manual {
			line("批准后只生成交接指令，仍需你在 IDE 发送。不会在后台启动会话。")
		} else {
			cost := ""
			if dev.Tool == "kiro" {
				cost = "，使用 Kiro 额度"
			}
			line("批准后将自动开始研发%s。进度在手机和控制台查看。", cost)
		}
	} else {
		line("这个模块还没有研发成员，批准前请先在电脑上添加。")
	}
	c.Manual = manual
	c.Plain = strings.TrimRight(b.String(), "\n") + fmt.Sprintf("\n仅限第 %d 版，不含推送、合并或发布。\n这个渠道用不了按钮：%s看设计稿、提出修改或批准。", d.Version, where)
	line("仅限第 %d 版，不含推送、合并或发布。", d.Version)
	c.Body = strings.TrimRight(b.String(), "\n")
	return c, nil
}

// needPhone answers a design card's button.
func needPhone(ctx context.Context, db *sql.DB, env Env, w *Work, title, option string, version int, request string) (string, string, error) {
	if option == PhonePreview || option == PhoneFeedback || option == PhonePass || option == PhonePick {
		return productPhone(ctx, db, env, w, title, option, version, request)
	}
	where := "回到电脑后打开 AgentRelay 控制台，在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里"
	designs, err := designsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return "", "", err
	}
	var d *Design
	for i := range designs {
		if designs[i].Version == version {
			d = &designs[i]
		}
	}
	latest := 0
	if len(designs) > 0 {
		latest = designs[len(designs)-1].Version
	}
	if d == nil {
		return title, "找不到这一版设计稿。" + where + "看最新一版。", nil
	}
	if version < latest && option != PhoneDesign {
		return title, fmt.Sprintf("**设计稿已更新**\n这张卡片对应第 %d 版，产品成员已提交第 %d 版。\n旧版不能再批准，本次操作没有启动研发。%s看第 %d 版。", version, latest, where, latest), nil
	}
	switch option {
	case PhoneDesign:
		var b strings.Builder
		if d.Kind == "plan" {
			fmt.Fprintf(&b, "**第 %d 版产品方案** · %s\n", d.Version, d.Member)
			for _, sec := range []struct {
				name  string
				items []string
			}{{"做什么", d.Points}, {"不做什么", d.Excludes}, {"交互流程", d.Flow}, {"研发验收要点", d.Checks}} {
				if len(sec.items) > 0 {
					b.WriteString("**" + sec.name + "**：" + strings.Join(sec.items, "；") + "\n")
				}
			}
			b.WriteString(where + "能看到方案报告全文。")
			if version < latest {
				fmt.Fprintf(&b, "\n这是旧版，已经有第 %d 版。", latest)
			}
			return title, b.String(), nil
		}
		fmt.Fprintf(&b, "**第 %d 版设计稿** · %s\n", d.Version, d.Member)
		for _, s := range d.Screens {
			state := ""
			switch {
			case s.File == "":
				state = "（文件不见了）"
			case s.Problem == "replaced":
				state = "（交付后被替换了，不能批准）"
			case s.Problem != "":
				state = "（没有交付记录，不能批准）"
			}
			fmt.Fprintf(&b, "%s %s%s\n", s.N, s.Name, state)
		}
		if len(d.Checks) > 0 {
			b.WriteString("**研发验收要点**：" + strings.Join(d.Checks, "；") + "\n")
		}
		b.WriteString(where + "能看到设计稿大图。")
		if version < latest {
			fmt.Fprintf(&b, "\n这是旧版，已经有第 %d 版。", latest)
		}
		return title, b.String(), nil
	case PhoneRevise:
		if d.Decision != nil {
			t, _, err := decidedBefore(ctx, db, d.Step, d.Version, latest)
			return title, t, err
		}
		return title, fmt.Sprintf("第 %d 版的修改意见请%s写：可以选是哪一张设计稿、写清楚要改什么。提交后产品成员出下一版，仍由你审核，研发不会开始。", d.Version, where), nil
	case PhoneApprove:
		// The channel's event key (the same for a repeated delivery) as a
		// decision request.
		r, err := DecideDesign(ctx, db, env, 0, Decide{Task: w.ID, Step: d.Step, Kind: "approve", Request: "phone-" + digest([]byte(request))[:40], Channel: "phone"})
		var bad Invalid
		if errors.As(err, &bad) {
			return title, string(bad) + "修改意见请" + strings.TrimPrefix(where, "回到电脑后") + "写。", nil
		}
		if err != nil {
			return "", "", err
		}
		if r.Done {
			return title, r.Text + "\n进度在手机和控制台查看。", nil
		}
		return title, r.Text, nil
	}
	return "", "", Invalid("无法识别这项操作。")
}
