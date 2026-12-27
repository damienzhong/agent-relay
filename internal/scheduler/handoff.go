package scheduler

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/redact"
	"agentrelay/internal/task"
)

// Options are the console's settings the scheduler follows.
type Options struct {
	// NoHandoff turns off the Kiro session handoff (R12.1); HandoffAt is
	// its threshold in percent, 0 is DefaultHandoffAt.
	NoHandoff bool
	HandoffAt float64
	// AutoModel turns on the automatic model choice (R11.1), off by
	// default.
	AutoModel bool
	// AllowedModels, when AutoModel is on, is the set of Kiro model IDs
	// the owner lets the automatic choice use; empty means no limit. A
	// task that took over an IDE session on a model outside this set does
	// not inherit it (it is routed within the set instead), so the model
	// never drifts out of range.
	AllowedModels []string
	// MaxRuns is how many runs may execute at once, over all tasks; 0 is
	// no limit.
	MaxRuns int
	// FullAccess is the owner's 「完全权限」 (Kiro): new runs get no
	// sandbox and every action is accepted (still audited).
	FullAccess bool
	// Loose is 「和 IDE 一样」 (Kiro), the owner's default: new runs get no
	// sandbox and only the owner's list is asked about (policy Env.Loose).
	// Off is 严格模式: the sandbox and the full rule table.
	Loose bool
	// LooseAllow are the groups of the owner's list turned to 直接做 under
	// Loose (policy.LooseGroups).
	LooseAllow map[string]bool
	// ProxyFallback is the Kiro model runs use, without the proxy, while
	// the proxy is down; "" waits for the proxy (setup.Settings).
	ProxyFallback string
}

// DefaultHandoffAt is the handoff threshold (verification/probes.md P54):
// Kiro compacts the history at 80%, and 95% of rounds grow the context by
// less than 20 points, so a round that starts below 60% rarely reaches
// the compaction.
const DefaultHandoffAt = 60.0

func (s *Scheduler) options() Options {
	if s.cfg.Options == nil {
		return Options{}
	}
	return s.cfg.Options()
}

func (o Options) handoffAt() float64 {
	if o.HandoffAt <= 0 || o.HandoffAt >= 100 {
		return DefaultHandoffAt
	}
	return o.HandoffAt
}

// directives are the words at the start of the owner's message that steer
// the round: /keep stays in the session (R12.2); /opus, /sonnet, /haiku
// name the model (R11.2).
type directives struct {
	keep   bool
	tier   string // "opus", "sonnet", "haiku" or ""
	effort string // 「强度 xhigh」「effort high」 anywhere in the message (kiro-bridge), or ""
}

// effortRE is 「强度 xhigh」 or 「effort high」: the thinking effort the owner
// names (kiro-bridge's override).
var effortRE = regexp.MustCompile(`(?i)(?:强度|思考深度|effort)\s*[:：=]?\s*(low|medium|high|xhigh)\b`)

// parseDirectives takes the directives off the start of msg.
func parseDirectives(msg string) (directives, string) {
	d, out := parseWords(msg)
	if m := effortRE.FindStringSubmatchIndex(out); m != nil {
		d.effort = strings.ToLower(out[m[2]:m[3]])
		if strings.TrimSpace(out[:m[0]]) == "" { // at the start: an instruction, taken off
			out = strings.TrimLeft(out[m[1]:], " ，,。\t\n")
		}
	}
	return d, out
}

// parseWords takes /keep, /opus, /sonnet, /haiku off the start of msg.
func parseWords(msg string) (directives, string) {
	var d directives
	rest := strings.TrimLeft(msg, " \t\n")
	for {
		word, after, _ := strings.Cut(rest, " ")
		if i := strings.IndexAny(word, "\n\t"); i >= 0 {
			word, after = word[:i], rest[i:]
		}
		switch strings.ToLower(strings.TrimRight(word, "。.!！")) {
		case "/keep":
			d.keep = true
		case "/opus", "/sonnet", "/haiku":
			d.tier = strings.TrimPrefix(strings.ToLower(strings.TrimRight(word, "。.!！")), "/")
		default:
			if rest == strings.TrimLeft(msg, " \t\n") {
				return d, msg // no directive: the message as it was
			}
			return d, rest
		}
		rest = strings.TrimLeft(after, " \t\n")
		if rest == "" {
			return d, ""
		}
	}
}

// handoffPrompt asks the old session for its handoff notes (kiro-bridge's
// prompt): read-only, the notes only.
func handoffPrompt(pct float64, next string) string {
	return fmt.Sprintf(`[AgentRelay · 会话交接]
这个会话的上下文已经用了 %.0f%%，接下来要换到新会话继续，新会话只能靠你这份交接说明接手。
这一轮不要执行任何新任务，不要改文件、不要跑会改动东西的命令；需要核对现状（分支、PR、文件是否存在）可以只读地查。
用户接下来要做的是：「%s」
交接说明用 markdown，包含：
1. 总目标和背景（一两句）
2. 已经完成的事、关键结论和关键数据
3. 当前进行到哪一步、还没做完的事
4. 涉及的仓库、分支、PR、文件路径、命令、服务和端口
5. 用户定下的决定、偏好和不能做的事
6. 和用户接下来这条消息直接相关的上下文
只输出交接说明本身。`, pct, oneLine(next, 300))
}

// handedOffPrompt is the new session's prompt: the notes, then the round.
func handedOffPrompt(notes, path, prompt string) string {
	return "这是接着上一个会话做的新会话。上一个会话的上下文快满了，它留下了下面这份交接说明（全文也存在 " + path + "）：\n\n<<<\n" +
		strings.TrimSpace(notes) + "\n>>>\n\n用户这一轮的消息：\n" + prompt
}

func oneLine(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// Round notes of the handoff, with the context usage after the colon (the
// card shows them in words): "handoff:<pct>" while the old session writes
// its notes, "handoff_done:<pct>" once the round runs in the new session,
// "handoff_failed:<pct>" when it stays in the old one.
const (
	NoteHandoffPrefix       = "handoff:"
	NoteHandoffDonePrefix   = "handoff_done:"
	NoteHandoffFailedPrefix = "handoff_failed:"
)

// handoff hands a Kiro round over to a new session when the session is
// full beyond the threshold (R12.1): the old session writes handoff notes
// in this run's first process, they are kept in the application data
// directory, and req is changed to start a new session with them. It
// returns the first process's result and whether the run ends with it
// (stopped, or the owner must fix something); credits are what it cost.
func (s *Scheduler) handoff(ctx context.Context, rs *runState, ex executor.Executor, req *executor.Request, d directives) (ended *executor.Result, credits float64) {
	info := rs.info
	opts := s.options()
	// Kiro and the custom models (design 第 3 版: 和 Kiro 一样); Codex and
	// Claude Code compact their own sessions.
	if opts.NoHandoff || d.keep || (info.Task.Executor != task.Kiro && info.Task.Executor != task.Custom) ||
		req.SessionID == "" || info.Kind != task.RunKindResume {
		return nil, 0
	}
	db := context.WithoutCancel(ctx)
	pct, ok, err := s.store.SessionContext(db, info.Task.ID)
	if err != nil {
		s.logf("scheduler: context of #%d: %v", info.Task.Number, err)
		return nil, 0
	}
	if !ok || pct < opts.handoffAt() {
		return nil, 0
	}
	n := strconv.Itoa(int(pct + 0.5))
	s.editRound(info.RoundID, func(m *roundMem) { m.notes = addNote(m.notes, NoteHandoffPrefix+n) })
	h := *req
	h.Prompt, h.Images = handoffPrompt(pct, rs.msg), nil
	res, err := ex.Run(ctx, h, s.callbacks(rs))
	rs.handoffIn, rs.handoffOut = res.InputTokens, res.OutputTokens
	failed := func() {
		s.editRound(info.RoundID, func(m *roundMem) {
			m.notes = dropNote(m.notes, NoteHandoffPrefix+n)
			m.notes = addNote(m.notes, NoteHandoffFailedPrefix+n)
		})
	}
	switch {
	case err != nil:
		s.logf("scheduler: handoff of #%d: %v", info.Task.Number, err)
		failed()
		return nil, 0
	case ctx.Err() != nil || res.Outcome == executor.Cancelled || res.NeedsOwner != "":
		return &res, res.Credits
	case res.Outcome != executor.Succeeded || strings.TrimSpace(res.Reply) == "":
		s.logf("scheduler: handoff of #%d: %s %s", info.Task.Number, res.Outcome, res.ErrorCode)
		failed()
		return nil, res.Credits
	}
	notes := strings.TrimSpace(res.Reply)
	if facts := s.handoffFacts(db, info.Task.ID, info.RoundID); facts != "" {
		notes += "\n\n" + facts
	}
	path, err := s.saveHandoff(info, notes)
	if err != nil {
		s.logf("scheduler: handoff notes of #%d: %v", info.Task.Number, err)
		failed()
		return nil, res.Credits
	}
	req.SessionID = ""
	req.Prompt = handedOffPrompt(notes, path, req.Prompt)
	rs.handedOff = true
	s.editRound(info.RoundID, func(m *roundMem) {
		m.notes = dropNote(m.notes, NoteHandoffPrefix+n)
		m.notes = addNote(m.notes, NoteHandoffDonePrefix+n)
	})
	return nil, res.Credits
}

// Bounds of the facts a handoff adds to the notes.
const (
	factOwnerLines = 8   // the owner's latest messages
	factRounds     = 8   // the latest rounds' results
	factTextRunes  = 300 // one message
	factFiles      = 8   // files named per round
)

// handoffFacts is what AgentRelay itself recorded of the conversation,
// added under the old session's notes: the owner's own words (latest
// first-hand, verbatim up to a bound) and how each round ended, from the
// stored evidence (branch, files, test, pushes and PRs). It needs no model,
// and the new session gets it even when the notes miss a decision or a
// path (Kiro Crew's session ledger: the record, not a summary, is the
// authority). The round being handed over is left out: its message
// follows the notes. "" when nothing is recorded.
func (s *Scheduler) handoffFacts(ctx context.Context, taskID, current int64) string {
	ms, _, err := s.store.ConvMessages(ctx, taskID)
	if err != nil {
		s.logf("scheduler: handoff facts of task %d: %v", taskID, err)
		return ""
	}
	var said, ended []string
	for _, m := range ms {
		if m.RoundID == current || m.Earlier {
			continue
		}
		at := m.At.Format("01-02 15:04")
		switch m.Role {
		case "owner":
			if t := oneLine(redact.Screen(m.Text), factTextRunes); t != "" {
				said = append(said, fmt.Sprintf("- %s「%s」", at, t))
			}
		case "ai":
			ended = append(ended, "- "+at+" "+roundFact(m))
		}
	}
	if len(said) == 0 && len(ended) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("## AgentRelay 记下的事实\n以下由 AgentRelay 从记录里整理，不是 AI 写的；和上面的说明对不上时，以这里为准。\n")
	if len(said) > 0 {
		b.WriteString("\n用户说过的话（原文，最近的在后）：\n")
		b.WriteString(strings.Join(tail(said, factOwnerLines), "\n"))
		b.WriteString("\n")
	}
	if len(ended) > 0 {
		b.WriteString("\n每一轮的结果：\n")
		b.WriteString(strings.Join(tail(ended, factRounds), "\n"))
		b.WriteString("\n")
	}
	return strings.TrimSpace(b.String())
}

// roundFact is one round's end in words, from its evidence.
func roundFact(m task.ConvMessage) string {
	parts := []string{roundStateWords(m.State, m.Reason)}
	var ev answerEvidence
	if m.Evidence != "" && json.Unmarshal([]byte(m.Evidence), &ev) == nil {
		if ev.Branch != "" {
			parts = append(parts, "分支 "+ev.Branch)
		}
		if ev.FilesTotal > 0 {
			var names []string
			for i, f := range ev.Files {
				if i == factFiles {
					break
				}
				names = append(names, f.Path)
			}
			more := ""
			if ev.FilesTotal > len(names) {
				more = " 等"
			}
			parts = append(parts, fmt.Sprintf("改了 %d 个文件：%s%s", ev.FilesTotal, strings.Join(names, "、"), more))
		}
		if ev.Test != nil {
			res := "通过"
			switch {
			case ev.Test.ExitCode < 0:
				res = "结果不明"
			case ev.Test.ExitCode > 0:
				res = fmt.Sprintf("没通过（退出码 %d）", ev.Test.ExitCode)
			}
			parts = append(parts, "测试 "+oneLine(redact.Screen(ev.Test.Command), 80)+" "+res)
		}
		for _, p := range ev.Proxies {
			what := "推送"
			if p.Kind == "pr" {
				what = "开 PR"
			}
			res := map[string]string{"succeeded": "成功", "failed": "没成功"}[p.State]
			if res == "" {
				res = "结果不明"
			}
			if p.State == "succeeded" && strings.HasPrefix(p.Result, "http") {
				res += " " + p.Result
			}
			parts = append(parts, what+" "+p.Branch+" "+res)
		}
	}
	return strings.Join(parts, " · ")
}

func roundStateWords(state, reason string) string {
	switch state {
	case task.RoundDone:
		return "做完了"
	case task.RoundNeedsOwner:
		return "要用户回到电脑前"
	case task.RoundNotDone:
		if reason == task.ReasonCancelled {
			return "用户中止了"
		}
		return "没做完"
	}
	if state == "" {
		return "结果不明"
	}
	return state
}

func tail(xs []string, n int) []string {
	if len(xs) > n {
		return xs[len(xs)-n:]
	}
	return xs
}

// saveHandoff keeps the notes with the task's data (R12.3), readable by
// the owner only.
func (s *Scheduler) saveHandoff(info task.RunInfo, notes string) (string, error) {
	dir := filepath.Join(s.cfg.AppData, "handoffs", strconv.FormatInt(info.Task.Number, 10))
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, s.now().Format("20060102-150405")+"-"+strconv.FormatInt(info.ID, 10)+".md")
	text := fmt.Sprintf("# 交接：#%d\n\n来源会话 %s，%s\n\n%s\n", info.Task.Number, info.Task.SessionID,
		s.now().Format(time.DateTime), strings.TrimSpace(notes))
	return path, os.WriteFile(path, []byte(text), 0o600)
}

func dropNote(notes []string, n string) []string {
	out := notes[:0:0]
	for _, x := range notes {
		if x != n {
			out = append(out, x)
		}
	}
	return out
}
