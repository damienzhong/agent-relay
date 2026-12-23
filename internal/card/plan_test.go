package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
)

// A proposal's card offers the choice: on Lark 交给研发团队 (when the
// project has a team) and 就在这里做 instead of 在这个会话里继续; on DingTalk
// it says what to reply.
func TestProposalCard(t *testing.T) {
	v := &taskView{TaskID: 1, Number: 9, RoundID: 4, Executor: "kiro", State: "done", First: "**这个比较大了**：要出方案。", PlanRound: 4, PlanTeam: "骑牛记账本 · 研发"}
	c := (pen{d: larkDialect, loc: time.UTC}).task(v)
	if len(c.Buttons) != 2 || c.Buttons[0].Text != "交给研发团队" || c.Buttons[0].Callback != (im.Callback{Object: im.CallbackPlan, ID: "4", Option: im.OptionHand}) ||
		c.Buttons[1].Callback.Option != im.OptionKeep {
		t.Fatalf("buttons %+v", c.Buttons)
	}
	v.PlanTeam = ""
	if c := (pen{d: larkDialect, loc: time.UTC}).task(v); len(c.Buttons) != 1 || c.Buttons[0].Text != "就在这里做" || !strings.Contains(c.Body, "给这个项目建团队") {
		t.Fatalf("no team: %+v\n%s", c.Buttons, c.Body)
	}
	v.PlanTeam = "骑牛记账本 · 研发"
	if c := (pen{d: dingDialect, loc: time.UTC}).task(v); len(c.Buttons) != 0 || !strings.Contains(c.Body, "回复「交给团队」或「就在这里做」") {
		t.Fatalf("dingtalk: %+v\n%s", c.Buttons, c.Body)
	}
}
