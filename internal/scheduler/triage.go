package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/modelroute"
	"agentrelay/internal/router"
	"agentrelay/internal/task"
)

// 对话里判断活的大小 (v7 第 3 步, 需求第 2、83 条): before a round of a
// console conversation runs, a model judges whether it is a small job for
// the conversation or a big one for an AI team (a plan, a design, several
// parts of the product). A big one does not run: the round ends with a
// proposal (task.ProposePending), and the console and the card offer
// 交给研发团队 or 就在这里接着聊 (就在这里做 on the phone).

// TeamChoice is the AI team a project's big job would go to: a module with
// a product and a development member.
type TeamChoice struct {
	TeamID, ModuleID int64
	Name             string // 「项目 · 团队」 as the proposal says it
}

// TeamFinder finds the team for a task's folders and carries out the
// owner's choice on a proposal from the chat (setup.Service).
type TeamFinder interface {
	TeamFor(ctx context.Context, folders []string) (TeamChoice, bool)
	// ChoosePlan is 交给研发团队 (op hand) or 就在这里做 (keep) on the
	// proposal of round; the answer is what to tell the owner.
	ChoosePlan(ctx context.Context, roundID int64, op, key string) string
}

var teamsMu sync.Mutex

// SetTeams sets the teams the judgment proposes, once they exist.
func (s *Scheduler) SetTeams(t TeamFinder) {
	teamsMu.Lock()
	s.teams = t
	teamsMu.Unlock()
}

func (s *Scheduler) teamFinder() TeamFinder {
	teamsMu.Lock()
	defer teamsMu.Unlock()
	return s.teams
}

// triageReply is what the judging model answers.
type triageReply struct {
	Size   string `json:"size"`
	Reason string `json:"reason"`
	Goal   string `json:"goal"`
	Carry  string `json:"carry"`
}

var triageJSON = regexp.MustCompile(`(?s)\{.*\}`)

func parseTriage(text string) (triageReply, error) {
	var r triageReply
	m := triageJSON.FindString(text)
	if m == "" {
		return r, errors.New("no JSON")
	}
	if err := json.Unmarshal([]byte(m), &r); err != nil {
		return r, err
	}
	r.Size = strings.ToLower(strings.TrimSpace(r.Size))
	if r.Size != "big" && r.Size != "small" {
		return r, fmt.Errorf("size %q", r.Size)
	}
	r.Reason, r.Goal, r.Carry = clip(flat(r.Reason), 60), clip(strings.TrimSpace(r.Goal), 300), clip(flat(r.Carry), 120)
	if r.Size == "big" && r.Goal == "" {
		return r, errors.New("a big job without a goal")
	}
	return r, nil
}

func flat(s string) string { return strings.Join(strings.Fields(s), " ") }

func clip(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// triagePrompt asks whether the message is a big job, with the last
// exchanges of the conversation.
func triagePrompt(msg string, earlier []task.ConvMessage, team string) string {
	var ctx strings.Builder
	n := 0
	for i := len(earlier) - 1; i >= 0 && n < 4; i-- {
		m := earlier[i]
		if strings.TrimSpace(m.Text) == "" {
			continue
		}
		who := "主人"
		if m.Role == "ai" {
			who = "AI"
		}
		ctx.WriteString(fmt.Sprintf("%s：%s\n", who, clip(flat(m.Text), 400)))
		n++
	}
	before := ""
	if ctx.Len() > 0 {
		lines := strings.Split(strings.TrimSpace(ctx.String()), "\n")
		for i, j := 0, len(lines)-1; i < j; i, j = i+1, j-1 {
			lines[i], lines[j] = lines[j], lines[i]
		}
		before = "前面聊过（最近几句）：\n" + strings.Join(lines, "\n") + "\n\n"
	}
	who := "这个项目还没有 AI 团队。"
	if team != "" {
		who = "这个项目有 AI 团队「" + team + "」，能按流程做：产品出方案和设计稿、研发实现、测试和验收。"
	}
	if r := []rune(msg); len(r) > 3000 {
		msg = string(r[:3000])
	}
	return fmt.Sprintf(`你是 AgentRelay 的项目负责人，只输出一行 JSON，不要解释，不要调用任何工具。
主人发来一句话（在电脑上的对话里，或者在手机上）。判断它是在对话里直接做完的小活，还是应该交给 AI 团队按流程做的大活。%s
- small：问问题、查原因、看状态、改几行代码、修一个小 bug、改文案、整理文件、写一段脚本，或者是对前面那件事的继续和确认（「改吧」「好」「继续」）。
- big：要先出产品方案或设计稿的新功能、改版、跨好几端或好几个模块的改动、要好几天的活。
拿不准就选 small。
输出（只这一行）：
{"size":"small|big","reason":"不超过 30 个字，说为什么大（small 时留空）","goal":"big 时：交给团队的一句目标，写清要做什么","carry":"big 时：交接要带上的前面聊过的要点，一句话"}

%s主人的话：
<<<
%s
>>>`, who, before, msg)
}

// proposalText is the round's answer when it is a big job.
func proposalText(r triageReply, team string) string {
	if team == "" {
		return fmt.Sprintf("**这个比较大了**：%s。这个项目还没有 AI 团队，建议先给它建一个，再交给团队按流程做；也可以就在这里接着聊。", strings.TrimRight(r.Reason, "。"))
	}
	return fmt.Sprintf("**这个比较大了**：%s。建议交给「%s」按流程做，我们刚才聊的内容会一起带过去。", strings.TrimRight(r.Reason, "。"), team)
}

// triage judges the round when it may be a big job; true when it ended
// the run with a proposal.
func (s *Scheduler) triage(ctx context.Context, rs *runState, ex executor.Executor, req executor.Request) bool {
	info := rs.info
	if info.Task.Executor != task.Kiro || (info.Kind != task.RunKindStart && info.Kind != task.RunKindResume) || rs.dir.tier != "" {
		return false
	}
	a, ok := ex.(Asker)
	if !ok {
		return false
	}
	db := context.WithoutCancel(ctx)
	if _, _, err := s.store.RoundOwnerText(db, info.RoundID); err != nil {
		return false // a round without the owner's words (an import's first round)
	}
	if settled, err := s.store.Settled(db, info.Task.ID); err != nil || settled {
		return false
	}
	finder := s.teamFinder()
	if finder == nil {
		return false // no teams known (the background wires them at start)
	}
	folders := append([]string{info.Workspace.RealPath}, moreFolders(info.Workspace)...)
	choice, found := finder.TeamFor(db, folders)
	if !found && info.Workspace.Kind != string(executor.WorkspaceGit) {
		return false // a folder that is not a project: nothing to hand over
	}
	earlier, _, err := s.store.ConvMessages(db, info.Task.ID)
	if err != nil {
		s.logf("scheduler: conversation of #%d: %v", info.Task.Number, err)
		return false
	}
	if len(earlier) > 0 && earlier[len(earlier)-1].RoundID == info.RoundID {
		earlier = earlier[:len(earlier)-1] // the message itself
	}
	models := s.withinAllowed(s.models(db, a, req))
	model := modelroute.Model(models, modelroute.Sonnet)
	ans, err := a.Ask(ctx, req, triagePrompt(rs.msg, earlier, choice.Name), model, "medium")
	if err != nil {
		s.logf("scheduler: judging #%d: %v", info.Task.Number, err)
		return false
	}
	rs.routeCredits += ans.Credits
	r, err := parseTriage(ans.Text)
	if err != nil {
		s.logf("scheduler: judging #%d: %v", info.Task.Number, err)
		return false
	}
	if r.Size != "big" {
		return false
	}
	unlock := s.lockTask(info.Task.ID)
	f, err := s.store.ProposePending(db, rs.id, rs.routeCredits, task.PlanInput{Reason: r.Reason, Goal: r.Goal, Carry: r.Carry,
		TeamID: choice.TeamID, ModuleID: choice.ModuleID})
	unlock()
	if errors.Is(err, task.ErrConflict) {
		return true // stopped meanwhile: the stop ended the round
	}
	if err != nil {
		s.logf("scheduler: proposal of #%d: %v", info.Task.Number, err)
		return false
	}
	s.roundEnded(db, info.Task.ID, f.RoundID, endDetails{reply: proposalText(r, choice.Name), plan: true, planTeam: choice.Name})
	s.startRun(f.Next.RunID)
	return true
}

// choosePlan carries out 交给研发团队 / 就在这里做 from the chat.
func (h handler) choosePlan(ctx context.Context, a router.Action) error {
	if a.Source == router.SourceReply {
		// A reply that only sounds like the choice, to a card without a
		// proposal: a message as any other.
		if _, err := h.s.store.Plan(ctx, a.Number); errors.Is(err, task.ErrNotFound) {
			return h.message(ctx, router.Action{Kind: router.Message, TaskID: a.TaskID, Text: a.Text}, false)
		}
	}
	if ok, err := h.once(ctx); !ok {
		return err
	}
	text := "这个按钮现在用不了，回到电脑上的「对话」里处理。"
	if f := h.s.teamFinder(); f != nil {
		text = f.ChoosePlan(ctx, a.Number, a.Word, h.ev.DedupKey)
	}
	return h.reply(ctx, Reply{Kind: ReplyNotice, Word: NoticeTeamReply, Reason: "交给团队", Text: text})
}
