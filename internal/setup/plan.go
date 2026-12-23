package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
)

// 对话里判断活的大小 (v7 第 3 步): the proposals the scheduler made in a
// conversation (task.Plan), the teams they may go to, and the owner's
// choice: 确认开工 (a need for the team, the conversation carried along) or
// 就在这里接着聊 (the round runs after all, and the conversation is not
// judged again).
const planAPI = "/api/console/chats/plan"

// PlanMember is a member the panel lists.
type PlanMember struct {
	Name  string `json:"name"`
	Role  string `json:"role"`
	Tool  string `json:"tool"`
	Model string `json:"model,omitempty"`
}

// PlanChoice is a team module a big job may go to.
type PlanChoice struct {
	TeamID   int64        `json:"team_id"`
	Team     string       `json:"team"`
	ModuleID int64        `json:"module_id"`
	Module   string       `json:"module"`
	Members  []PlanMember `json:"members"`
	Problem  string       `json:"problem,omitempty"` // why it cannot take the job now (no handoff folder)
}

// ChatPlan is a proposal in an open conversation.
type ChatPlan struct {
	RoundID  int64        `json:"round_id"`
	State    string       `json:"state"`
	Reason   string       `json:"reason"`
	Goal     string       `json:"goal"`
	Carry    string       `json:"carry,omitempty"`
	TeamID   int64        `json:"team_id"`
	ModuleID int64        `json:"module_id"`
	WorkID   int64        `json:"work_id,omitempty"`
	Work     string       `json:"work,omitempty"` // T-n
	Project  string       `json:"project"`        // the folder a new team would be for
	Choices  []PlanChoice `json:"choices"`
}

// eligible reports whether a module can take a big job: it has a product
// member (who writes the plan and the design) and a development member.
func eligible(m team.Module) (product int64, ok bool) {
	dev := false
	for _, a := range m.Members {
		if a.Role == "product" && product == 0 {
			product = a.ID
		}
		if a.Role == "dev" {
			dev = true
		}
	}
	return product, product != 0 && dev
}

// planChoices are the team modules of the folders that can take a big
// job, the teams in their order.
func (s *Service) planChoices(ctx context.Context, folders []string) ([]PlanChoice, error) {
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return nil, err
	}
	in := map[string]bool{}
	for _, f := range folders {
		in[f] = true
		if real, err := filepath.EvalSymlinks(f); err == nil {
			in[real] = true
		}
	}
	out := []PlanChoice{}
	for _, t := range ts {
		if !in[t.Project] {
			continue
		}
		problem := ""
		if p := team.HandoffProblem(t.Handoff, s.places(t.Project)); p != "" {
			problem = p
		}
		for _, m := range t.Modules {
			if _, ok := eligible(m); !ok {
				continue
			}
			c := PlanChoice{TeamID: t.ID, Team: t.Name, ModuleID: m.ID, Module: m.Name, Members: []PlanMember{}, Problem: problem}
			for _, a := range m.Members {
				c.Members = append(c.Members, PlanMember{Name: a.Name, Role: a.Role, Tool: a.Tool, Model: a.Model})
			}
			out = append(out, c)
		}
	}
	return out, nil
}

func choiceName(c PlanChoice) string {
	if c.Module == "" || strings.EqualFold(c.Module, c.Team) {
		return c.Team
	}
	return c.Team + " · " + c.Module
}

// TeamFor implements scheduler.TeamFinder: the first module of the
// folders' teams that can take a big job.
func (s *Service) TeamFor(ctx context.Context, folders []string) (scheduler.TeamChoice, bool) {
	cs, err := s.planChoices(ctx, folders)
	if err != nil {
		s.logf("plan: teams: %v", err)
		return scheduler.TeamChoice{}, false
	}
	if len(cs) == 0 {
		return scheduler.TeamChoice{}, false
	}
	return scheduler.TeamChoice{TeamID: cs[0].TeamID, ModuleID: cs[0].ModuleID, Name: choiceName(cs[0])}, true
}

// convFolders are the folders of a conversation's workspace.
func (s *Service) convFolders(ctx context.Context, c task.Conversation) []string {
	out := []string{c.WorkspaceAt}
	if w, err := s.tasks.Workspace(ctx, c.WorkspaceID); err == nil {
		for _, f := range w.Folders {
			out = append(out, f.RealPath)
		}
	}
	return out
}

// chatPlans are a conversation's proposals by round.
func (s *Service) chatPlans(ctx context.Context, c task.Conversation) (map[int64]*ChatPlan, error) {
	ps, err := s.tasks.Plans(ctx, c.TaskID)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	choices, err := s.planChoices(ctx, s.convFolders(ctx, c))
	if err != nil {
		return nil, err
	}
	out := map[int64]*ChatPlan{}
	for _, p := range ps {
		cp := &ChatPlan{RoundID: p.RoundID, State: p.State, Reason: p.Reason, Goal: p.Goal, Carry: p.Carry, TeamID: p.TeamID,
			ModuleID: p.ModuleID, WorkID: p.WorkID, Project: c.WorkspaceAt, Choices: choices}
		if p.WorkID != 0 {
			cp.Work = team.Code(p.WorkID)
		}
		out[p.RoundID] = cp
	}
	return out, nil
}

// planAct is POST /api/console/chats/plan.
type planAct struct {
	Key      string `json:"key"`
	TaskID   int64  `json:"task_id"`
	RoundID  int64  `json:"round_id"`
	Op       string `json:"op"` // hand or keep
	Goal     string `json:"goal"`
	TeamID   int64  `json:"team_id"`
	ModuleID int64  `json:"module_id"`
}

var keyClean = regexp.MustCompile(`[^A-Za-z0-9_-]`)

func (s *Server) plan(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "只能提交。"})
		return
	}
	var in planAct
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	dec.DisallowUnknownFields()
	if dec.Decode(&in) != nil || dec.Decode(new(any)) != io.EOF {
		writeJSON(w, http.StatusBadRequest, map[string]string{"error": "没有提交成功，刷新页面再试一次。"})
		return
	}
	out, err := s.svc.planDo(r.Context(), in)
	s.chatAnswer(w, out, err)
}

// chatAnswer writes the answer of a 对话 request: the result, a refusal in
// the owner's words, or a short message with the cause in the log.
func (s *Server) chatAnswer(w http.ResponseWriter, out any, err error) {
	var refused scheduler.ConsoleRefused
	var bad team.Invalid
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, out)
	case errors.As(err, &refused):
		writeJSON(w, http.StatusConflict, map[string]string{"error": string(refused)})
	case errors.As(err, &bad):
		writeJSON(w, http.StatusConflict, map[string]string{"error": string(bad)})
	case errors.Is(err, task.ErrNotFound):
		writeJSON(w, http.StatusNotFound, map[string]string{"error": "找不到这个对话了，刷新一下再试。"})
	default:
		s.svc.logf("chats: %v", err)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "出错了，刷新页面再试一次。"})
	}
}

// planResult is what the plan request answers.
type planResult struct {
	WorkID int64  `json:"work_id,omitempty"`
	Work   string `json:"work,omitempty"`
	TeamID int64  `json:"team_id,omitempty"`
	TaskID int64  `json:"task_id,omitempty"`
}

func (s *Service) planDo(ctx context.Context, in planAct) (planResult, error) {
	key := keyClean.ReplaceAllString(in.Key, "")
	if len(key) < 8 {
		return planResult{}, scheduler.ConsoleRefused("没有提交成功，刷新页面再试一次。")
	}
	if len(key) > 40 {
		key = key[:40]
	}
	p, err := s.tasks.Plan(ctx, in.RoundID)
	if err != nil {
		return planResult{}, err
	}
	if p.TaskID != in.TaskID {
		return planResult{}, task.ErrNotFound
	}
	if p.State != task.PlanProposed {
		return planResult{}, scheduler.ConsoleRefused("这个提议已经处理过了，刷新一下看看。")
	}
	c, err := s.tasks.Conversation(ctx, p.TaskID)
	if err != nil {
		return planResult{}, err
	}
	switch in.Op {
	case "keep":
		return s.planKeep(ctx, p, key)
	case "hand":
		return s.planHand(ctx, c, p, in, key)
	}
	return planResult{}, scheduler.ConsoleRefused("不认识的操作，刷新页面再试一次。")
}

// planKeep is 就在这里接着聊: the round's message runs in the conversation
// after all, and the conversation is not judged again.
func (s *Service) planKeep(ctx context.Context, p task.Plan, key string) (planResult, error) {
	s.mu.Lock()
	b := s.cfg.Console
	s.mu.Unlock()
	cc, ok := b.(ConsoleChat)
	if !ok {
		return planResult{}, scheduler.ConsoleRefused("后台还没有准备好，等几秒再试。")
	}
	t, err := s.tasks.Task(ctx, p.TaskID)
	if err != nil {
		return planResult{}, err
	}
	bind := t.BindingID // the task's own chat (the phone's or the notification chat)
	text, _, err := s.tasks.RoundOwnerText(ctx, p.RoundID)
	if err != nil {
		return planResult{}, err
	}
	if err := s.tasks.SettlePlan(ctx, p.RoundID, task.PlanKept, 0); errors.Is(err, task.ErrConflict) {
		return planResult{}, scheduler.ConsoleRefused("这个提议已经处理过了，刷新一下看看。")
	} else if err != nil {
		return planResult{}, err
	}
	sent, err := cc.SendConsole(ctx, bind, scheduler.ConsoleMessage{Key: "keep-" + key, TaskID: p.TaskID, Text: text})
	if err != nil {
		return planResult{}, err
	}
	return planResult{TaskID: sent.TaskID}, nil
}

// planHand is 确认开工: a need for the module's product member, with the
// conversation so far as its material, and the conversation marked 交给团队.
func (s *Service) planHand(ctx context.Context, c task.Conversation, p task.Plan, in planAct, key string) (planResult, error) {
	goal := strings.TrimSpace(in.Goal)
	if goal == "" {
		goal = p.Goal
	}
	if goal == "" || utf8.RuneCountInString(goal) > 600 {
		return planResult{}, scheduler.ConsoleRefused("请写一句交给团队的目标，最多 600 个字。")
	}
	choices, err := s.planChoices(ctx, s.convFolders(ctx, c))
	if err != nil {
		return planResult{}, err
	}
	var pick *PlanChoice
	for i := range choices {
		if choices[i].TeamID == in.TeamID && choices[i].ModuleID == in.ModuleID {
			pick = &choices[i]
		}
	}
	if pick == nil {
		return planResult{}, scheduler.ConsoleRefused("这个团队现在接不了这件事（没有产品或研发成员），换一个，或者先去团队页配好成员。")
	}
	t, err := s.teamRow(ctx, pick.TeamID)
	if err != nil {
		return planResult{}, err
	}
	env := s.workEnv(t)
	ts, err := team.List(ctx, s.db)
	if err != nil {
		return planResult{}, err
	}
	var product int64
	for _, x := range ts {
		for _, m := range x.Modules {
			if x.ID == pick.TeamID && m.ID == pick.ModuleID {
				product, _ = eligible(m)
			}
		}
	}
	request := fmt.Sprintf("conv-%d-%s", p.RoundID, key)
	if len(request) > 64 {
		request = request[:64]
	}
	md, err := s.convExport(ctx, c, p)
	if err != nil {
		return planResult{}, err
	}
	rel, sum, err := team.SaveUpload(ctx, s.db, env, pick.TeamID, 0, request, "对话记录.md", []byte(md))
	if err != nil {
		return planResult{}, err
	}
	full := goal
	if p.Carry != "" {
		full += "\n\n前面聊过的要点：" + p.Carry
	}
	full += "\n\n这件事是从 AgentRelay 的对话「" + chatTitle(c.Title) + "」交过来的，前面聊的内容见附件「对话记录.md」。"
	if utf8.RuneCountInString(full) > team.MaxGoal {
		full = string([]rune(full)[:team.MaxGoal])
	}
	res, err := s.createNeed(ctx, t, env, pick.ModuleID, team.NeedIntake{MemberID: product, Goal: full, Request: request,
		Materials: []team.Material{{Path: rel, SHA: sum, Size: int64(len(md))}}})
	if err != nil {
		return planResult{}, err
	}
	id, _ := res.(map[string]any)["id"].(int64)
	if err := s.tasks.SettlePlan(ctx, p.RoundID, task.PlanHanded, id); err != nil && !errors.Is(err, task.ErrConflict) {
		return planResult{}, err
	}
	return planResult{WorkID: id, Work: team.Code(id), TeamID: pick.TeamID}, nil
}

// convExport is the conversation so far, for the team: what the owner
// said and the AI's conclusions, oldest first (already redacted).
func (s *Service) convExport(ctx context.Context, c task.Conversation, p task.Plan) (string, error) {
	ms, _, err := s.tasks.ConvMessages(ctx, c.TaskID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# 对话记录：%s\n\n", chatTitle(c.Title))
	fmt.Fprintf(&b, "- 项目：%s（%s）\n- 交给团队的原因：%s\n", c.Workspace, c.WorkspaceAt, p.Reason)
	if p.Carry != "" {
		fmt.Fprintf(&b, "- 要带上的要点：%s\n", p.Carry)
	}
	b.WriteString("\n")
	for _, m := range ms {
		if m.RoundID == p.RoundID && m.Role == "ai" {
			continue // the proposal itself
		}
		who := "主人"
		if m.Role == "ai" {
			who = "AI"
		}
		text := m.Text
		if m.Role == "ai" {
			text, _ = splitAnswer(text)
		}
		fmt.Fprintf(&b, "## %s · %s\n\n%s\n\n", who, m.At.Format(time.DateTime), strings.TrimSpace(text))
	}
	out := b.String()
	if len(out) > team.MaxUpload-1024 {
		out = out[:team.MaxUpload-1024]
		out = strings.ToValidUTF8(out, "") + "\n\n…（太长了，后面截掉了）\n"
	}
	return out, nil
}

// ChoosePlan implements scheduler.TeamFinder: 交给研发团队 or 就在这里做 on a
// proposal's card in the chat, with the proposal's goal and team (the
// first one that can take it when the proposal named none). The answer is
// what the chat says back.
func (s *Service) ChoosePlan(ctx context.Context, roundID int64, op, key string) string {
	p, err := s.tasks.Plan(ctx, roundID)
	if errors.Is(err, task.ErrNotFound) {
		return "找不到这个提议了。"
	}
	if err != nil {
		s.logf("plan: %v", err)
		return "出错了，回到电脑上的「对话」里再试一次。"
	}
	in := planAct{Key: keyClean.ReplaceAllString(key, ""), TaskID: p.TaskID, RoundID: roundID, TeamID: p.TeamID, ModuleID: p.ModuleID}
	if len(in.Key) < 8 {
		in.Key = fmt.Sprintf("chat%08d%s", roundID, in.Key)
	}
	if len(in.Key) > 40 {
		in.Key = in.Key[len(in.Key)-40:]
	}
	switch op {
	case "keep":
		in.Op = "keep"
	case "hand":
		in.Op = "hand"
		if in.TeamID == 0 {
			c, err := s.tasks.Conversation(ctx, p.TaskID)
			if err == nil {
				if cs, err := s.planChoices(ctx, s.convFolders(ctx, c)); err == nil && len(cs) > 0 {
					in.TeamID, in.ModuleID = cs[0].TeamID, cs[0].ModuleID
				}
			}
			if in.TeamID == 0 {
				return "这个项目还没有能接这件事的 AI 团队。回到电脑上，在「对话」里点「给这个项目建团队」，建好后再交过去；或者回「就在这里做」。"
			}
		}
	default:
		return "不认识这个选择。"
	}
	r, err := s.planDo(ctx, in)
	var refused scheduler.ConsoleRefused
	var bad team.Invalid
	switch {
	case errors.As(err, &refused):
		return string(refused)
	case errors.As(err, &bad):
		return string(bad)
	case err != nil:
		s.logf("plan: %v", err)
		return "出错了，回到电脑上的「对话」里再试一次。"
	case op == "keep":
		return "好，就在这里做，这个对话以后不再提议交给团队。"
	}
	return fmt.Sprintf("已交给团队，是 %s。产品成员出完方案和设计稿会发审稿卡片给你；前面聊的内容一起带过去了。", r.Work)
}
