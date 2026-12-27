package team

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"agentrelay/internal/redact"
)

// The phone's side of a product version (P2.3.3): the product card (成品卡,
// and the new version's card after feedback) with 查看成品, 反馈修改 and
// 通过体验，交给测试, each naming its version: tapped on an old card it
// changes nothing and points at the latest version. A chat cannot mark a
// picture, so 反馈修改 points at the console's product page (the
// controlled detail). Nothing here calls an AI.

// ProductCard is the card of a need's latest product version waiting for
// the owner: project, task, version, the summary, what was not run, the
// media and the local try, who tests it and that passing only sends this
// version to test, never a release.
func ProductCard(ctx context.Context, db *sql.DB, env Env, id int64) (Card, error) {
	w, project, err := phoneWork(ctx, db, env, id)
	if err != nil {
		return Card{}, err
	}
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil || len(products) == 0 {
		return Card{}, fmt.Errorf("team: no product of %s: %v", Code(id), err)
	}
	p := products[len(products)-1]
	c := Card{Task: id, Kind: "product", Version: p.N, Title: project + " / " + Code(id) + " · " + w.Title, Solo: solo(w)}
	where := "回到电脑在「AI 团队 → 协作任务 → " + Code(id) + "」里"
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	if readOnly(w) {
		// 只读的活交上来 (17a ⑫): what was done and what was not, 选做法
		// (its ways, the butler's ask) or 收下; never 请体验成品.
		// Solo on a read card is 收下 (a research report).
		c.Read, c.Solo = true, research(w)
		done, not := readDone(&p)
		if research(w) {
			c.Title = project + " / " + Code(id) + " 调研报告交上来了"
		} else {
			c.Title = project + " / " + Code(id) + " 交上来了 · 只读"
		}
		if p.Verdict != "已完成" {
			c.NoPass = true
			line("**第 %d 版没有做完** · %s", p.N, p.Member)
		} else {
			line("%s · %s · 只读，没改文件", p.Member, flowLine(w))
		}
		if len(done) > 0 {
			line("**做到了**：%s", clipRunes(strings.Join(done, "；"), 300))
		}
		if len(not) > 0 {
			line("**没做**：%s，要你先选做法。", clipRunes(strings.Join(not, "；"), 200))
		}
		if len(done) == 0 && len(p.Summary) > 0 {
			line("**结论**：%s", clipRunes(strings.Join(p.Summary, "；"), 300))
		}
		ask, err := ReadAsk(ctx, db, w, products)
		if err != nil {
			return Card{}, err
		}
		if ask == nil && !research(w) {
			c.NoPass = true // nothing to choose: 在电脑上看 only
		}
		line("只读的活不发「请体验成品」：没有东西要体验，也不合进 main。")
		body := strings.TrimRight(b.String(), "\n")
		if redact.Screen(body) != body {
			body = fmt.Sprintf("**第 %d 版**\n交上来的东西里有像密钥的敏感内容，为了安全没有把详情发到手机。%s查看。", p.N, where)
		}
		c.Body, c.Plain = body, body+"\n这个渠道用不了按钮："+where+"看。"
		return c, nil
	}
	switch p.Verdict {
	case "已完成":
		if p.N > 1 {
			line("**新版成品 · 第 %d 版**（按设计第 %d 版）· %s", p.N, p.Design, p.Member)
		} else {
			line("**成品第 %d 版**（按设计第 %d 版）· %s", p.N, p.Design, p.Member)
		}
	case "超出设计":
		c.NoPass = true
		line("**成品第 %d 版超出了已批准的设计**（第 %d 版）· %s", p.N, p.Design, p.Member)
		line("不当成新版，不能送测。%s决定交产品改设计，还是让研发按已批准的设计重做。", where)
	default:
		c.NoPass = true
		line("**成品第 %d 版没有做完** · %s", p.N, p.Member)
	}
	line("%s", flowLine(w))
	if len(p.Summary) > 0 {
		label := "改动摘要"
		if p.N > 1 {
			label = "本版改动"
		}
		line("**%s**：%s", label, strings.Join(p.Summary, "；"))
	}
	if p.N > 1 {
		if prev := products[len(products)-2]; prev.Decision != nil && prev.Decision.Kind == "revise" {
			if n := sentMarks(prev.Marks); n > 0 {
				line("回应你对第 %d 版的 %d 条标注反馈。", prev.N, n)
			} else {
				line("回应你的修改意见。")
			}
		}
	}
	if len(p.Cover) > 0 {
		var miss []string
		for _, c := range p.Cover {
			if c.Missing {
				miss = append(miss, c.Point)
			}
		}
		if len(miss) > 0 {
			line("**验收要点未覆盖 %d 条**：%s", len(miss), clipRunes(strings.Join(miss, "；"), 300))
		} else {
			line("**验收要点**：%d 条都对上了测试或证据", len(p.Cover))
		}
	}
	var untested []string
	for _, ck := range p.Untested {
		untested = append(untested, ck.Item+"（"+ResultNames[ck.Result]+"）")
	}
	line("**研发自测**：已实测 %d 项", len(p.Tested))
	if len(untested) > 0 {
		line("**尚未实测**：%s", strings.Join(untested, "、"))
	}
	var pics []string
	for _, m := range p.Media {
		if m.Kind == "image" && m.Problem == "" {
			pics = append(pics, m.Name+"（"+sourceWord(m.Source)+"）")
		}
	}
	if len(pics) > 0 {
		line("**截图**：%s", strings.Join(pics, "、"))
	}
	if p.NoVideo != "" {
		line("**录屏**：%s", p.NoVideo)
	}
	if p.Try != nil {
		if p.Try.Ready {
			line("**本机试用**：已核对版本、设备、身份、环境和演示数据，%s打开。", where)
		} else {
			line("**本机试用**：缺%s，不能直接打开，先看截图或录屏。", strings.Join(p.Try.Missing, "、"))
		}
	}
	if !c.NoPass && solo(w) {
		line("没有单独验收：通过就是你同意把第 %d 版合进 main，研发自测就是证据。合进 main 仍按团队的发布开关，不含部署授权。", p.N)
	} else if !c.NoPass {
		qa, err := memberOfRole(ctx, db, w.TeamID, w.ModuleID, "qa")
		if err != nil {
			return Card{}, err
		}
		var visible bool
		_ = db.QueryRowContext(ctx, "SELECT ide_visible FROM ai_team WHERE id=?", w.TeamID).Scan(&visible)
		c.Manual = visible || w.Mode == "manual"
		switch {
		case qa == nil:
			line("这个模块还没有质量成员，通过体验前请先在电脑上添加。")
		case c.Manual:
			line("通过后只生成给「%s」的测试交接指令，仍需你在 IDE 发送，不在后台启动会话。", qa.Name)
		default:
			line("通过后由「%s」在独立会话里测试这一版。", qa.Name)
		}
		line("仅送测第 %d 版，不含发布授权。", p.N)
	}
	body := strings.TrimRight(b.String(), "\n")
	if redact.Screen(body) != body {
		// Something like a credential: no details leave the Mac.
		body = fmt.Sprintf("**成品第 %d 版**\n这一版的交付说明里有像密钥的敏感内容，为了安全没有把详情发到手机。%s查看。", p.N, where)
		if !c.NoPass && solo(w) {
			body += fmt.Sprintf("\n没有单独验收：通过就是同意第 %d 版合进 main，不含部署授权。", p.N)
		} else if !c.NoPass {
			body += fmt.Sprintf("\n仅送测第 %d 版，不含发布授权。", p.N)
		}
	}
	c.Body = body
	c.Plain = body + "\n这个渠道用不了按钮：" + where + "看成品、反馈修改或通过体验。"
	return c, nil
}

func sourceWord(s string) string {
	if s == "" {
		return "未标明来源"
	}
	return s
}

func sentMarks(marks []Mark) int {
	n := 0
	for _, m := range marks {
		if m.Sent {
			n++
		}
	}
	return n
}

// productPhone answers a product card's button.
func productPhone(ctx context.Context, db *sql.DB, env Env, w *Work, title, option string, version int, request string) (string, string, error) {
	where := "回到电脑后打开 AgentRelay 控制台，在「AI 团队 → 协作任务 → " + Code(w.ID) + "」里"
	products, err := productsOf(ctx, db, w, env.Handoff)
	if err != nil {
		return "", "", err
	}
	var p *Product
	for i := range products {
		if products[i].N == version {
			p = &products[i]
		}
	}
	latest := 0
	if len(products) > 0 {
		latest = products[len(products)-1].N
	}
	if p == nil {
		return title, "找不到这一版成品。" + where + "看最新一版。", nil
	}
	if version < latest && option != PhonePreview {
		return title, fmt.Sprintf("**成品已更新**\n这张卡片对应成品第 %d 版，研发已交第 %d 版。\n第 %d 版的按钮已失效，本次没有送测也没有反馈。%s看第 %d 版。", version, latest, version, where, latest), nil
	}
	switch option {
	case PhonePick:
		n, err := ReadAsk(ctx, db, w, products)
		if err != nil {
			return "", "", err
		}
		if n == nil || n.State != "open" {
			return title, "这次没有要你选的做法了。" + where + "看。", nil
		}
		return title, n.Text + "\n回到电脑在「" + Code(w.ID) + "」里点一种做法。", nil
	case PhonePreview:
		var sent int
		_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_resend WHERE step_id=? AND state='sent'", p.Step).Scan(&sent)
		return title, previewText(p, version < latest, latest, where, sent), nil
	case PhoneFeedback:
		if p.Decision != nil {
			t, _, err := productDecided(ctx, db, p.Step, p.N, latest)
			return title, t, err
		}
		return title, fmt.Sprintf("这个渠道不支持在图上标注。请%s打开成品第 %d 版，在截图上框选或画箭头、写要改什么；发送前能看到接收的研发成员和要带的材料。等你标注期间不调用模型。", where, p.N), nil
	case PhonePass:
		r, err := DecideProduct(ctx, db, env, 0, Decide{Task: w.ID, Step: p.Step, Kind: "approve", Request: "phone-" + digest([]byte(request))[:40], Channel: "phone"})
		var bad Invalid
		if errors.As(err, &bad) {
			return title, string(bad), nil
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

// previewText is 查看成品 on the phone: the version, the self-test, the
// media with where each comes from, the local try, and where to see the
// pictures themselves.
func previewText(p *Product, old bool, latest int, where string, sent int) string {
	var b strings.Builder
	line := func(format string, args ...any) { fmt.Fprintf(&b, format+"\n", args...) }
	line("**成品第 %d 版** · %s · 摘要 %s", p.N, p.Member, short(p.Digest))
	for _, c := range p.Tested {
		line("%s %s", ResultNames[c.Result], c.Item)
	}
	for _, c := range p.Untested {
		line("尚未实测（%s）%s", ResultNames[c.Result], c.Item)
	}
	for _, m := range p.Media {
		if m.Problem != "" {
			line("%s %s：%s", m.N, m.Name, mediaProblem(m))
			continue
		}
		line("%s %s（%s）", m.N, m.Name, sourceWord(m.Source))
	}
	if sent > 0 {
		line("这一版的 %d 个原件已经发到这个私聊，往上翻就能看到。", sent)
	} else if len(p.Media) > 0 {
		line("截图和录屏还没有发到手机。")
	}
	if p.Samples != "" {
		line("纯后端的请求与响应样例写在交付说明里。")
	}
	b.WriteString(where + "能看原图、录屏和本机试用入口。")
	if old {
		fmt.Fprintf(&b, "\n这是旧版，已经有第 %d 版。", latest)
	}
	text := b.String()
	if redact.Screen(text) != text {
		return fmt.Sprintf("成品第 %d 版的说明里有像密钥的敏感内容，没有发到手机。%s查看。", p.N, where)
	}
	return text
}
