package scheduler

import (
	"context"
	"strings"
	"testing"

	"agentrelay/internal/task"
)

// 自动选模型: off, the executor's setting runs; on, a tool-less turn on the
// haiku model picks the tier, which maps to the account's model; the
// card's footer and the run record the choice; a task's tier only goes up;
// /opus names it; a continuation-free failed choice runs the default.
func TestModelRoute(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	auto := false
	f.s.cfg.Options = func() Options { return Options{AutoModel: auto} }
	k := f.exec[task.Kiro]
	k.models = []string{"claude-haiku-5.5", "claude-sonnet-5.5", "claude-opus-5.5", "grok-4.7"}

	f.send(f.text(chatA, "看下状态"))
	l := f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	checkf(t, l.req.Model == "" && len(k.asks) == 0, "auto off: %+v asks %v", l.req, k.asks)

	auto = true
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"一般改代码"}`}
	r2 := f.followUp(f.taskOf(r1), "改一下登录页", false)
	l2 := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l2.req.Model == "claude-sonnet-5.5" && l2.req.Effort == "medium", "routed %+v", l2.req)
	checkf(t, len(k.asks) == 1 && strings.HasPrefix(k.asks[0], "claude-haiku-5.5|low|") && strings.Contains(k.asks[0], "改一下登录页"),
		"asks %v", k.asks)
	end := f.endCard(r2)
	checkf(t, end.Model == "claude-sonnet-5.5" && end.Effort == "medium" && end.Route == "自动选的中档", "card %+v", end)
	checkf(t, f.str(`SELECT model || ' ' || effort || ' ' || route_tier || ' ' || route_reason || ' ' || round(route_credits, 2) FROM run WHERE round_id=?`, r2) ==
		"claude-sonnet-5.5 medium sonnet 自动选的中档 0.01", "run %s", f.str(`SELECT model || ' ' || route_tier FROM run WHERE round_id=?`, r2))

	// Only up: haiku chosen, sonnet kept.
	k.answers = []string{`{"tier":"haiku","effort":"low","reason":"查个数"}`}
	r3 := f.followUp(f.taskOf(r1), "现在几个文件", false)
	l3 := f.started(task.Kiro)
	f.waitRound(r3, task.RoundDone)
	checkf(t, l3.req.Model == "claude-sonnet-5.5", "only up %+v", l3.req)
	// The footer does not repeat itself: same tier as before, no words.
	checkf(t, f.endCard(r3).Route == "", "same tier again %q", f.endCard(r3).Route)
	// A higher tier says so, in fixed words (not the classifier's reason).
	k.answers = []string{`{"tier":"opus","effort":"high","reason":"架构设计，涉及三个模块"}`}
	r3b := f.followUp(f.taskOf(r1), "把缓存层整个重新设计", false)
	l3b := f.started(task.Kiro)
	f.waitRound(r3b, task.RoundDone)
	checkf(t, l3b.req.Model == "claude-opus-5.5" && f.endCard(r3b).Route == "升到最强档", "raised %+v %q", l3b.req, f.endCard(r3b).Route)

	// /opus: no turn, the owner's tier.
	asks := len(k.asks)
	r4 := f.followUp(f.taskOf(r1), "/opus 重新设计缓存", false)
	l4 := f.started(task.Kiro)
	f.waitRound(r4, task.RoundDone)
	checkf(t, l4.req.Model == "claude-opus-5.5" && l4.req.Prompt == "重新设计缓存" && len(k.asks) == asks, "owner %+v", l4.req)
	checkf(t, f.endCard(r4).Route == "你指定的", "route %q", f.endCard(r4).Route)

	// A new task whose choice fails: the strongest tier with high effort,
	// like kiro-bridge; the reason says so.
	k.answers = nil
	f.send(f.text(chatA, "/new 另一件事"))
	l5 := f.started(task.Kiro)
	r5 := f.lastRound(chatA)
	f.waitRound(r5, task.RoundDone)
	checkf(t, l5.req.Model == "claude-opus-5.5" && l5.req.Effort == "high" && f.endCard(r5).Route == "没判断出来，用最强档", "failed choice %+v %q", l5.req, f.endCard(r5).Route)
	// 「强度 xhigh」 at the start names the effort and is taken off the
	// message; the tier is still chosen.
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"改代码"}`}
	f.send(f.text(chatA, "/new 强度 xhigh 修一下登录"))
	l6 := f.started(task.Kiro)
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	checkf(t, l6.req.Model == "claude-sonnet-5.5" && l6.req.Effort == "xhigh" && l6.req.Prompt == "修一下登录", "effort %+v", l6.req)
}

// An account without Claude models: the tier runs the default model with
// the chosen effort.
func TestModelRouteWithoutClaude(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{AutoModel: true} }
	k := f.exec[task.Kiro]
	k.models = []string{"grok-4.7", "kimi-k3"}
	k.answers = []string{`{"tier":"opus","effort":"high","reason":"架构设计"}`}
	f.send(f.text(chatA, "设计一下"))
	l := f.started(task.Kiro)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	checkf(t, l.req.Model == "" && l.req.Effort == "high" && strings.HasPrefix(k.asks[0], "|low|"), "request %+v asks %v", l.req, k.asks)
	checkf(t, f.str(`SELECT route_tier FROM run WHERE round_id=?`, r) == "opus", "tier")
}

// titledSessions tells the title of the sessions the runs resume.
type titledSessions struct {
	cleanedSessions
	titles map[string]string
}

func (s *titledSessions) SessionTitle(_ context.Context, exec task.Executor, id string) string {
	if exec != task.Kiro {
		return ""
	}
	return s.titles[id]
}

// A round that resumes a session tells the classifier the session's title
// (kiro-bridge: 会话标题); a new task has no session and no title.
func TestModelRouteTellsSessionTitle(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{AutoModel: true} }
	f.s.cfg.Sessions = &titledSessions{titles: map[string]string{"kiro-session-1": "重构支付模块"}}
	k := f.exec[task.Kiro]
	k.models = []string{"claude-haiku-5.5", "claude-sonnet-5.5", "claude-opus-5.5"}
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"改代码"}`, `{"tier":"opus","effort":"high","reason":"重构"}`}
	f.send(f.text(chatA, "看下状态"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	checkf(t, len(k.asks) == 1 && !strings.Contains(k.asks[0], "会话标题") && !strings.Contains(k.asks[0], "接着已有会话"), "new task asks %v", k.asks)
	r2 := f.followUp(f.taskOf(r1), "继续", false)
	l2 := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l2.req.SessionID == "kiro-session-1", "resumed %q", l2.req.SessionID)
	checkf(t, len(k.asks) == 2 && strings.Contains(k.asks[1], "会话标题：「重构支付模块」"), "follow-up asks %v", k.asks)
}

// ideSessions tells the IDE settings of the sessions the runs resume.
type ideSessions struct {
	cleanedSessions
	settings map[string][2]string
}

func (s *ideSessions) SessionSettings(_ context.Context, exec task.Executor, id string) (string, string) {
	if exec != task.Kiro {
		return "", ""
	}
	v := s.settings[id]
	return v[0], v[1]
}

// A task that took over an IDE session goes on with the session's model
// and effort, as the IDE would, without the automatic choice; 「强度 …」
// still names the effort. A task a message began is chosen as before, and
// a session model the account does not have is chosen too.
func TestModelRouteKeepsTheIDESession(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options { return Options{AutoModel: true} }
	sessions := &ideSessions{settings: map[string][2]string{"kiro-session-1": {"claude-opus-5.5", "high"}}}
	f.s.cfg.Sessions = sessions
	k := f.exec[task.Kiro]
	k.models = []string{"claude-haiku-5.5", "claude-sonnet-5.5", "claude-opus-5.5"}
	k.answers = []string{`{"tier":"sonnet","effort":"medium","reason":"改代码"}`, `{"tier":"haiku","effort":"low","reason":"发个文件"}`}
	f.send(f.text(chatA, "看下状态"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	taskID := f.taskOf(r1)
	// A task a message began: chosen (its session is not imported).
	r2 := f.followUp(taskID, "把报告发给我", false)
	l2 := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l2.req.SessionID == "kiro-session-1" && l2.req.Model == "claude-sonnet-5.5" && len(k.asks) == 2, "message task %+v asks %d", l2.req, len(k.asks))
	// The same session taken over from the IDE: its own settings, no choice.
	f.sql(`UPDATE task SET source='session_import' WHERE id=?`, taskID.ID)
	r3 := f.followUp(taskID, "把这报告发给我看看", false)
	l3 := f.started(task.Kiro)
	f.waitRound(r3, task.RoundDone)
	checkf(t, l3.req.Model == "claude-opus-5.5" && l3.req.Effort == "high" && len(k.asks) == 2, "imported %+v asks %d", l3.req, len(k.asks))
	checkf(t, f.endCard(r3).Route == IDEReason, "route %q", f.endCard(r3).Route)
	// 「强度 low」 in the message: the session's model, that effort.
	r4 := f.followUp(taskID, "强度 low 再发一次", false)
	l4 := f.started(task.Kiro)
	f.waitRound(r4, task.RoundDone)
	checkf(t, l4.req.Model == "claude-opus-5.5" && l4.req.Effort == "low", "effort named %+v", l4.req)
	// A model the account does not have: the automatic choice.
	sessions.settings["kiro-session-1"] = [2]string{"claude-opus-9", "high"}
	k.answers = []string{`{"tier":"opus","effort":"high","reason":"重构"}`}
	r6 := f.followUp(taskID, "重构一下", false)
	l6 := f.started(task.Kiro)
	f.waitRound(r6, task.RoundDone)
	checkf(t, l6.req.Model == "claude-opus-5.5" && f.endCard(r6).Route != IDEReason, "unknown model %+v %q", l6.req, f.endCard(r6).Route)
}

// 可用模型范围: with AutoModel on and an allowed set, the automatic choice
// stays in the set, and a task that took over an IDE session on a model
// outside the set does not inherit it — it is routed within the set.
func TestModelRouteAllowedRange(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.Options = func() Options {
		return Options{AutoModel: true, AllowedModels: []string{"claude-opus-5.5", "claude-sonnet-5.5"}}
	}
	sessions := &ideSessions{settings: map[string][2]string{"kiro-session-1": {"claude-opus-4.8", "high"}}}
	f.s.cfg.Sessions = sessions
	k := f.exec[task.Kiro]
	k.models = []string{"claude-sonnet-5.5", "claude-opus-4.8", "claude-opus-5.5"}
	k.answers = []string{`{"tier":"opus","effort":"high","reason":"重构"}`, `{"tier":"opus","effort":"high","reason":"接着"}`}
	f.send(f.text(chatA, "重构这个模块"))
	l1 := f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	// Auto opus picks the allowed opus (5.5), never the out-of-range 4.8.
	checkf(t, l1.req.Model == "claude-opus-5.5", "auto within range %+v", l1.req)
	taskID := f.taskOf(r1)
	// Taken over from the IDE on claude-opus-4.8 (out of range): not
	// inherited; routed within the set to 5.5.
	f.sql(`UPDATE task SET source='session_import' WHERE id=?`, taskID.ID)
	r2 := f.followUp(taskID, "接着改", false)
	l2 := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l2.req.Model == "claude-opus-5.5" && f.endCard(r2).Route != IDEReason,
		"out-of-range session not inherited %+v %q", l2.req, f.endCard(r2).Route)
}
