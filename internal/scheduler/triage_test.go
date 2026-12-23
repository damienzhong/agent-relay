package scheduler

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

type fakeTeams struct{ choice TeamChoice }

func (t fakeTeams) TeamFor(context.Context, []string) (TeamChoice, bool) {
	return t.choice, t.choice.TeamID != 0
}

func (t fakeTeams) ChoosePlan(_ context.Context, round int64, op, key string) string {
	return fmt.Sprintf("chose %s on %d", op, round)
}

// A big job does not run: the round ends done with a proposal (recorded
// with the team it would go to), nothing is started, the card offers the
// choice. A small one runs as before; once the owner keeps a
// conversation, it is not judged again; the phone's rounds are judged too,
// and the card's buttons or a reply to it choose.
func TestTriage(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	ex := f.exec[task.Kiro]
	ex.models = []string{"claude-haiku-4.5", "claude-sonnet-4.5", "claude-opus-4.5"}
	f.s.SetTeams(fakeTeams{TeamChoice{TeamID: 3, ModuleID: 4, Name: "骑牛记账本 · 研发"}})

	ex.answers = []string{`{"size":"big","reason":"要出方案和设计稿，还要改两端","goal":"安卓导出加「分享到微信」","carry":"乱码已修好"}`}
	sent, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "big", WorkspaceID: 1, Text: "安卓导出能不能也加个分享到微信"})
	if err != nil {
		t.Fatal(err)
	}
	var round int64
	f.db.QueryRow(`SELECT MAX(id) FROM round WHERE task_id = ?`, sent.TaskID).Scan(&round)
	f.waitRound(round, task.RoundDone)
	checkf(t, len(ex.requests()) == 0, "a big job ran: %+v", ex.requests())
	checkf(t, len(ex.asks) == 1 && strings.HasPrefix(ex.asks[0], "claude-sonnet-4.5|medium|") && strings.Contains(ex.asks[0], "骑牛记账本 · 研发"), "asks %v", ex.asks)
	p, err := f.store.Plan(f.ctx, round)
	checkf(t, err == nil && p.State == task.PlanProposed && p.TeamID == 3 && p.ModuleID == 4 && p.Goal == "安卓导出加「分享到微信」", "plan %+v %v", p, err)
	end := f.endCard(round)
	checkf(t, end.State == CardDone && strings.Contains(end.Reply, "这个比较大了") && strings.Contains(end.Reply, "骑牛记账本 · 研发") &&
		end.PlanRound == round && end.PlanTeam == "骑牛记账本 · 研发", "card %+v", end)
	ms, _, _ := f.store.ConvMessages(f.ctx, sent.TaskID)
	checkf(t, len(ms) == 2 && strings.Contains(ms[1].Text, "这个比较大了"), "messages %+v", ms)

	// A small one runs.
	ex.answers = []string{`{"size":"small","reason":"","goal":"","carry":""}`}
	if _, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "small", TaskID: sent.TaskID, Text: "先把文件名再检查一遍"}); err != nil {
		t.Fatal(err)
	}
	l := f.started(task.Kiro)
	checkf(t, l.req.Prompt == "先把文件名再检查一遍", "small job %+v", l.req)
	f.idle()

	// Kept in the conversation: not judged again.
	if err := f.store.SettlePlan(f.ctx, round, task.PlanKept, 0); err != nil {
		t.Fatal(err)
	}
	asks := len(ex.asks)
	if _, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "kept", TaskID: sent.TaskID, Text: "那就在这里做吧"}); err != nil {
		t.Fatal(err)
	}
	f.started(task.Kiro)
	f.idle()
	checkf(t, len(ex.asks) == asks, "a kept conversation was judged again")

	// The phone's messages are judged too; a button on the card chooses.
	ex.answers = []string{`{"size":"big","reason":"新的设置页","goal":"给安卓加设置页","carry":""}`}
	f.send(f.text(chatA, "/new 给安卓加一个新的设置页"))
	phoneRound := f.lastRound(chatA)
	f.waitRound(phoneRound, task.RoundDone)
	checkf(t, len(ex.asks) == asks+1 && f.endCard(phoneRound).PlanRound == phoneRound, "phone proposal %v", ex.asks)
	f.send(f.button(chatA, im.Callback{Object: im.CallbackPlan, ID: fmt.Sprint(phoneRound), Option: im.OptionHand}))
	checkf(t, f.lastReply().Text == fmt.Sprintf("chose hand on %d", phoneRound), "reply %+v", f.lastReply())
	asks = len(ex.asks)

	// A judgment that fails lets the round run.
	ex.answers = nil
	if _, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "fail", WorkspaceID: 1, Text: "做一个新功能"}); err != nil {
		t.Fatal(err)
	}
	f.started(task.Kiro)
	f.idle()
}

func TestParseTriage(t *testing.T) {
	for _, c := range []struct {
		in string
		ok bool
	}{
		{`{"size":"big","reason":"x","goal":"y"}`, true},
		{"好的：\n```json\n{\"size\":\"small\"}\n```", true},
		{`{"size":"big","reason":"x"}`, false},
		{`{"size":"huge"}`, false},
		{`没有 JSON`, false},
	} {
		if _, err := parseTriage(c.in); (err == nil) != c.ok {
			t.Errorf("%q: %v", c.in, err)
		}
	}
}
