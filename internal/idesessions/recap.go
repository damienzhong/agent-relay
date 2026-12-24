package idesessions

import (
	"context"
	"regexp"
	"strings"

	"agentrelay/internal/task"
)

// recapTurns is how many of a session's last turns are searched for the
// owner's last request: the latest ones may be AgentRelay's own prompts
// (an approval's continuation, a handoff).
const recapTurns = 6

// Bounds of the recap's two lines (runes).
const (
	maxRecapAsk   = 150
	maxRecapReply = 200
)

// Prompts AgentRelay itself puts into a session as the owner's message
// (kiro.ApprovedPrompt / DeclinedPrompt, handoffPrompt): not a request.
// The 主人 forms are the wording before 用户; older sessions still have them.
var ownPromptPrefixes = []string{"用户已同意：", "用户没有同意：", "主人已同意：", "主人没有同意：", "[AgentRelay · 会话交接]"}

// recap is what a taken-over session was last doing, as lines for the
// /use reply: the owner's last request and the assistant's last reply.
// "" when the session has neither.
func recap(turns []Turn) string {
	var ask, reply string
	for i := len(turns) - 1; i >= 0; i-- {
		if reply == "" {
			reply = turns[i].Last
			if reply == "" {
				reply = turns[i].Assistant
			}
		}
		if a := ownerAsk(turns[i].User); a != "" {
			ask = a
			break
		}
	}
	var lines []string
	if ask != "" {
		lines = append(lines, "最近一个任务："+recapLine(ask, maxRecapAsk))
	}
	if reply != "" {
		lines = append(lines, "最后的回复："+recapLine(reply, maxRecapReply))
	}
	return strings.Join(lines, "\n")
}

// ownerAsk is the owner's own words in a session's user message: without
// the parts AgentRelay adds around a phone message (Scheduler.prompt's
// file lines, the summary of a session that could not be resumed, the
// handoff notes), "" for AgentRelay's own prompts.
func ownerAsk(text string) string {
	text = strings.TrimSpace(text)
	for _, p := range ownPromptPrefixes {
		if strings.HasPrefix(text, p) {
			return ""
		}
	}
	if _, after, ok := cutLast(text, "用户这一轮的消息：\n"); ok {
		text = after
	} else if _, after, ok := cutLast(text, "主人这一轮的消息：\n"); ok {
		text = after
	}
	if strings.HasPrefix(text, "原会话没法直接续上") {
		if _, after, ok := cutLast(text, "\n\n"); ok {
			text = after
		}
	}
	var kept []string
	for _, l := range strings.Split(text, "\n") {
		if strings.HasPrefix(l, "用户发来了文件：") || strings.HasPrefix(l, "用户发来的文件没有收到：") || strings.HasPrefix(l, "主人发来了文件：") || strings.HasPrefix(l, "主人发来的文件没有收到：") {
			continue
		}
		kept = append(kept, l)
	}
	return strings.TrimSpace(strings.Join(kept, "\n"))
}

func cutLast(s, sep string) (before, after string, found bool) {
	i := strings.LastIndex(s, sep)
	if i < 0 {
		return s, "", false
	}
	return s[:i], s[i+len(sep):], true
}

// recapLine is text on one line, without markdown's bold and code marks
// (the reply card shows text as it is), cut at n runes.
func recapLine(text string, n int) string {
	text = strings.NewReplacer("**", "", "`", "").Replace(text)
	return oneLineCut(text, n)
}

func oneLineCut(s string, n int) string {
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// sessionRecap reads the recap of session id on a line on exec: a Kiro
// session from the owner's records, else (on a Codex line) a Codex
// thread. Failures leave it out of the reply.
func (s *Service) sessionRecap(ctx context.Context, exec task.Executor, id string) string {
	var turns []Turn
	var err error
	if ks, ferr := s.owner.Find(id); ferr == nil {
		turns, err = ks.LastTurns(recapTurns)
	} else if exec == task.Codex && s.cfg.Codex != nil {
		turns, err = s.cfg.Codex.Turns(ctx, id, recapTurns)
	}
	if err != nil {
		s.logf("idesessions: last turns of %s: %v", id, err)
		return ""
	}
	return recap(turns)
}

// withRecap puts the recap of session id between head and tail of a
// reply.
func (s *Service) withRecap(ctx context.Context, exec task.Executor, id, head, tail string) string {
	r := s.sessionRecap(ctx, exec, id)
	if r == "" {
		return head + tail
	}
	return head + "\n" + r + "\n" + tail
}

// SessionSettings implements scheduler.SessionSettings: the model and
// effort Kiro session id runs with in the IDE, from the owner's sessions.
// Values that could not be a kiro-cli argument are left out.
func (s *Service) SessionSettings(_ context.Context, exec task.Executor, id string) (model, effort string) {
	if exec != task.Kiro {
		return "", ""
	}
	ks, err := s.owner.Find(id)
	if err != nil {
		return "", ""
	}
	if settingValue.MatchString(ks.Model) {
		model = ks.Model
	}
	if settingValue.MatchString(ks.Effort) {
		effort = ks.Effort
	}
	return model, effort
}

// settingValue is a model or effort as kiro-cli takes it.
var settingValue = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// SessionTitle implements scheduler.SessionTitles: the title of Kiro
// session id, from the owner's sessions (shared with the IDE) or
// AgentRelay's own KIRO_HOME. Codex threads have none here.
func (s *Service) SessionTitle(_ context.Context, exec task.Executor, id string) string {
	if exec != task.Kiro {
		return ""
	}
	for _, st := range []KiroStore{s.owner, s.own} {
		if ks, err := st.Find(id); err == nil {
			return strings.TrimSpace(ks.Title)
		}
	}
	return ""
}
