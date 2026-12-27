package setup

import (
	"context"
	"errors"
	"path/filepath"
	"regexp"
	"strings"

	"agentrelay/internal/team"
)

// 手机上跟管家说话 (v26 16a-phone ⑦～⑨): 「骑牛记：设置页的字号改成跟随系统」
// names a team (its name or its project's folder) and goes to its butler:
// a question is answered, anything else is recommended for and the card
// comes when the butler has thought (就这么办 · 回电脑配; a reply 「按新功能
// 做」 changes the flow). 团队现在怎么样 alone answers for every team.

var sayRE = regexp.MustCompile(`^(.{1,30}?)\s*[：:]\s*(\S[\s\S]*)$`)

var allNowRE = regexp.MustCompile(`^(团队|各个团队|几个团队)(现在|目前)?(怎么样|咋样|进度怎么样|在做什么|在干嘛)[了呀啊吗？?。!！]*$`)

// teamByWord finds the one team word names: its name or project folder
// contains it (case-insensitive), or it contains the team's name.
func teamByWord(ts []team.Team, word string) (*team.Team, bool) {
	w := strings.ToLower(strings.TrimSpace(word))
	if w == "" {
		return nil, false
	}
	var hit []*team.Team
	for i := range ts {
		name := strings.ToLower(ts[i].Name)
		base := strings.ToLower(filepath.Base(ts[i].Project))
		if name == w || base == w {
			return &ts[i], true
		}
		if strings.Contains(name, w) || strings.Contains(base, w) || strings.Contains(w, name) {
			hit = append(hit, &ts[i])
		}
	}
	if len(hit) == 1 {
		return hit[0], true
	}
	return nil, false
}

// PhoneSay is a message from the phone that may be for a team's butler:
// ok false when it is not (it goes to the conversation as before).
func (s *Service) PhoneSay(ctx context.Context, text, request string) (title, reply string, ok bool) {
	text = strings.TrimSpace(text)
	ts, err := team.List(ctx, s.db)
	if err != nil || len(ts) == 0 {
		return "", "", false
	}
	if allNowRE.MatchString(text) {
		var parts []string
		for _, t := range ts {
			env, err := s.TeamEnv(ctx, t.ID)
			if err != nil {
				continue
			}
			now, err := team.TeamNow(ctx, s.db, env, t.ID, s.now())
			if err != nil {
				s.logf("butler now %d: %v", t.ID, err)
				continue
			}
			parts = append(parts, "**"+t.Name+"**\n"+now)
		}
		return "管家", strings.Join(parts, "\n\n") + "\n（本机直接查的，没有调用 AI）", true
	}
	m := sayRE.FindStringSubmatch(text)
	if m == nil {
		return "", "", false
	}
	t, found := teamByWord(ts, m[1])
	if !found {
		return "", "", false
	}
	req := "phone-" + shortKey(request)
	out, err := s.butlerSay(ctx, butlerPost{Team: t.ID, Goal: m[2], Request: req}, "phone", nil)
	title = "管家 · " + t.Name
	var bad team.Invalid
	if errors.As(err, &bad) {
		return title, string(bad), true
	}
	if err != nil {
		s.logf("butler say %d: %v", t.ID, err)
		return title, "管家现在接不了，请回到电脑在团队的工作台跟它说。", true
	}
	if out.Kind == "qa" {
		if out.Note.State == "thinking" {
			return title, "管家在想，答好了发给你。", true
		}
		return title, out.Note.Answer, true
	}
	if out.Rec.State == "thinking" {
		return title, "收到。管家在想按哪种流程走、用谁，想好了发卡片给你（好模型要想十几到几十秒）。", true
	}
	// Ready at once (the butler could not think): the plan in words.
	p, err := team.PlanFor(ctx, s.db, *out.Rec, "")
	if err != nil {
		return title, "收到，回到电脑在团队的工作台里看推荐。", true
	}
	return title, team.RecText(t.Name, *out.Rec, p) + "\n回电脑在工作台点「就这么办」或「我来配」。", true
}

// shortKey makes an event's dedup key a request id.
func shortKey(k string) string {
	d := team.Digest([]byte(k))
	if len(d) > 40 {
		d = d[:40]
	}
	return d
}

// AcceptRec is 就这么办 on recommendation id with flow ("" the
// recommended one): the members it lacks are hired, then the work is
// handed to the one who starts. The answer says what happened.
func (s *Service) AcceptRec(ctx context.Context, id int64, flow, request string) (string, error) {
	r, err := team.RecByID(ctx, s.db, id)
	if err != nil {
		return "", err
	}
	if r.State == "accepted" && r.Task > 0 {
		return "这件已经交给团队了，是 " + team.Code(r.Task) + "。", nil
	}
	if r.State != "ready" {
		return "这次推荐已经处理过了；要做的话，再跟管家说一次。", nil
	}
	p, err := team.PlanFor(ctx, s.db, r, flow)
	if err != nil {
		return "", err
	}
	if p.Flow == team.FlowAnswer {
		// 管家直接答: nothing to hand over.
		if _, err := team.DecideRec(ctx, s.db, id, "accepted", team.FlowAnswer, 0, s.now()); err != nil {
			return "", err
		}
		return "好，就这样，没有派成员。", nil
	}
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return "", err
	}
	var t *team.Team
	for i := range ts {
		if ts[i].ID == r.Team {
			t = &ts[i]
		}
	}
	if t == nil || len(t.Modules) == 0 {
		return "找不到这个团队了。", nil
	}
	mod := t.Modules[0]
	if hire := team.HireFor(p); len(hire) > 0 {
		if _, err := s.changeTeam(ctx, team.Change{Action: "hire", TeamID: t.ID, ModuleID: mod.ID, Revision: t.Revision, Members: hire}); err != nil {
			return "", err
		}
		if p, err = team.PlanFor(ctx, s.db, r, p.Flow); err != nil {
			return "", err
		}
	}
	lead := "dev"
	if p.Flow == team.NeedFeature {
		lead = "product"
	}
	if p.Flow == team.NeedResearch {
		lead = "research"
	}
	var who int64
	var name string
	for _, m := range p.Members {
		if m.Role == lead && m.Member > 0 {
			who, name = m.Member, m.Name
		}
	}
	if who == 0 {
		return "这个团队还没有能开工的成员，回到电脑在工作台「我来配」。", nil
	}
	env, err := s.TeamEnv(ctx, t.ID)
	if err != nil {
		return "", err
	}
	task, existing, err := team.CreateNeed(ctx, s.db, env, team.NeedIntake{TeamID: t.ID, ModuleID: mod.ID, MemberID: who, Goal: r.Goal, Flow: p.Flow,
		Models: team.PlanModels(p), Manual: t.IDEVisible, Request: "rec-" + shortKey(request)})
	if err != nil {
		return "", err
	}
	if _, err := team.DecideRec(ctx, s.db, id, "accepted", p.Flow, task, s.now()); err != nil {
		return "", err
	}
	s.WakeTeam()
	if existing {
		return "同样的事已经交给团队了，是 " + team.Code(task) + "。", nil
	}
	return "好，按「" + team.NeedFlowNames[p.Flow] + "」交给" + name + "，是 " + team.Code(task) + "。做到要你看的地方会再找你。", nil
}

// PhoneRec is a tap or a reply on a recommendation's card: br-ok 就这么办,
// br-pc 回电脑配, or a flow word (flow-small …) that does it in that flow.
func (s *Service) PhoneRec(ctx context.Context, id int64, word, request string) (string, string) {
	title := "管家"
	r, err := team.RecByID(ctx, s.db, id)
	if err != nil {
		return title, "找不到这次推荐了。"
	}
	switch {
	case word == "br-pc":
		if r.State == "ready" {
			if _, err := team.DecideRec(ctx, s.db, id, "manual", "", 0, s.now()); err != nil {
				s.logf("butler rec %d manual: %v", id, err)
			}
		}
		return title, "好，回到电脑在团队的工作台里配：「" + r.Goal + "」已经记下，打开工作台点交活就行。"
	case word == "br-ok" || strings.HasPrefix(word, "flow-"):
		flow := strings.TrimPrefix(word, "flow-")
		if word == "br-ok" {
			flow = ""
		}
		text, err := s.AcceptRec(ctx, id, flow, request)
		var bad team.Invalid
		if errors.As(err, &bad) {
			return title, string(bad)
		}
		if err != nil {
			s.logf("butler rec %d accept: %v", id, err)
			return title, "没能交给团队，请回到电脑在工作台里处理。"
		}
		return title, text
	}
	return title, "这句我没听懂。要换流程，回「按新功能做」「按小改动做」「按修问题做」或「按一个人干」。"
}

// PhoneNote is a tap on an ask's option (bn-0 …).
func (s *Service) PhoneNote(ctx context.Context, id int64, choice int, request string) (string, string) {
	n, err := team.NoteByID(ctx, s.db, id)
	if err != nil {
		return "管家", "找不到这件事了。"
	}
	env, err := s.TeamEnv(ctx, n.Team)
	if err != nil {
		return "管家", "读不到这个团队的配置，请回到电脑处理。"
	}
	was := n.State
	_, text, err := team.ChooseNote(ctx, s.db, env, id, choice, request, s.now())
	var bad team.Invalid
	if errors.As(err, &bad) {
		return "管家", string(bad)
	}
	if err != nil {
		s.logf("butler note %d: %v", id, err)
		return "管家", "没能处理，请回到电脑在团队的工作台里看。"
	}
	s.WakeTeam()
	if was == "open" {
		if r := s.readNext(ctx, env, n, choice, "phone"); r != "" {
			text += r
		}
	}
	return "管家", text
}
