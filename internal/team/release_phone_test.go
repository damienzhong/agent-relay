package team

import (
	"context"
	"strings"
	"testing"
)

// The release cards on the phone (P3): 查看计划 posts the confirm card, only
// the owner's verified private chat approves, an old card or a stale plan
// moves nothing, a double tap runs once, and no card carries a local path.

func (f *relFx) tap(option, request string) string {
	f.t.Helper()
	_, text, _, err := PhoneAction(f.ctx, f.db, f.env, f.id, option, request)
	if err != nil {
		f.t.Fatalf("%s: %v", option, err)
	}
	return text
}

func TestReleasePhone(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	var posted []Card
	f.env.Post = func(_ context.Context, c Card) { posted = append(posted, c) }

	// Not the owner (no verified private chat): nothing, not even the
	// confirm card.
	f.env.Phone = nil
	if text := f.tap(ReleaseOption("view", r.ID, ""), "lark:v0"); !strings.Contains(text, "核对不了你是项目主人") || len(posted) != 0 {
		t.Fatalf("view without owner %q %d", text, len(posted))
	}
	if text := f.tap(ReleaseOption("ok", r.ID, r.Digest), "lark:ok0"); !strings.Contains(text, "核对不了你是项目主人") || f.rel(r.ID).State != "plan" {
		t.Fatalf("ok without owner %q", text)
	}

	f.env.Phone = (&fakePhone{}).rcpt(0)
	n, _ := ReleaseCard(f.ctx, f.db, f.env, r.ID, false)
	if n.Variant != RelNotice || n.Kind != "release" || !strings.Contains(n.Body, "等待你批准发布") || !strings.Contains(n.Plain, "钉钉上没有按钮") ||
		strings.Contains(n.Body, "这一版 已通过") || homePathRE.MatchString(n.Body) {
		t.Fatalf("notice %+v", n)
	}
	if text := f.tap(ReleaseOption("view", r.ID, ""), "lark:v1"); !strings.Contains(text, "确认卡") || len(posted) != 1 || posted[0].Variant != RelConfirm || posted[0].Digest != r.Digest {
		t.Fatalf("view %q %+v", text, posted)
	}
	if writes(f.prog) != 0 {
		t.Fatal("viewing wrote")
	}

	// An old card: a digest that is not the plan's.
	if text := f.tap(ReleaseOption("ok", r.ID, "0000000"), "lark:old"); !strings.Contains(text, "已失效") || f.rel(r.ID).State != "plan" {
		t.Fatalf("old card %q", text)
	}

	// The approval, tapped twice (two events): one approval, one run.
	if text := f.tap(ReleaseOption("ok", r.ID, r.Digest), "lark:ok1"); !strings.Contains(text, "进度会发到这个私聊") {
		t.Fatalf("ok %q", text)
	}
	got := f.rel(r.ID)
	if got.Channel != "phone" {
		t.Fatalf("approved on %q", got.Channel)
	}
	if text := f.tap(ReleaseOption("ok", r.ID, r.Digest), "lark:ok2"); strings.Contains(text, "进度会发到这个私聊") {
		t.Fatalf("second tap approved again %q", text)
	}
	got = f.run(r.ID)
	if got.State != "live" || calls(f.prog, "merge") != 1 || calls(f.prog, "deploy") != 1 {
		t.Fatalf("after phone approval %s merge %d deploy %d", got.State, calls(f.prog, "merge"), calls(f.prog, "deploy"))
	}
	live, _ := ReleaseCard(f.ctx, f.db, f.env, r.ID, false)
	if live.Variant != RelLive || !strings.Contains(live.Body, "上线验证通过") || homePathRE.MatchString(live.Body) {
		t.Fatalf("live card %+v", live)
	}
	// A tap on the used card after it went live: nothing written.
	before := writes(f.prog)
	f.tap(ReleaseOption("ok", r.ID, r.Digest), "lark:ok3")
	f.run(r.ID)
	if writes(f.prog) != before {
		t.Fatal("a used card wrote")
	}
}

// 验证失败的卡：查看回滚方案只出确认回滚卡，不执行回滚；确认回滚要另一张卡上的按
// 钮（回滚计划自己的摘要），原发布卡的按钮不能用来回滚。
func TestReleasePhoneRollback(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Checks = append(p.Checks[:3], VerifyCheck{"记账服务", "近 2 分钟错误率 3.8%，超过 1% 上限", false})
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	var posted []Card
	f.env.Post = func(_ context.Context, c Card) { posted = append(posted, c) }
	f.env.Phone = (&fakePhone{}).rcpt(0)
	fault, _ := ReleaseCard(f.ctx, f.db, f.env, r.ID, false)
	if fault.Variant != RelFault || !strings.Contains(fault.Body, "3.8%") || !strings.Contains(fault.Body, "尚未回滚") {
		t.Fatalf("fault card %+v", fault)
	}
	if text := f.tap(ReleaseOption("rb", r.ID, ""), "lark:rb1"); !strings.Contains(text, "查看方案不会执行回滚") || len(posted) != 1 || posted[0].Variant != RelRollback {
		t.Fatalf("rollback view %q %+v", text, posted)
	}
	if calls(f.prog, "rollback") != 0 {
		t.Fatal("viewing the rollback ran it")
	}
	rb := f.rel(posted[0].Release)
	// The release's own digest on the rollback: refused.
	if text := f.tap(ReleaseOption("ok", rb.ID, r.Digest), "lark:rbok0"); !strings.Contains(text, "已失效") {
		t.Fatalf("release digest on rollback %q", text)
	}
	f.tap(ReleaseOption("ok", rb.ID, rb.Digest), "lark:rbok1")
	p = platform(t, f.prog)
	p.Checks = []VerifyCheck{{"线上版本", "全部实例已切换至 v1.7.2", true}}
	setPlatform(t, f.prog, p)
	rb = f.run(rb.ID)
	if rb.State != "rolled_back" || calls(f.prog, "rollback") != 1 {
		t.Fatalf("rollback %s %d", rb.State, calls(f.prog, "rollback"))
	}
	if c, _ := ReleaseCard(f.ctx, f.db, f.env, rb.ID, false); c.Variant != RelRolled || !strings.Contains(c.Body, "不自动") && !strings.Contains(c.Body, "再次授权") {
		t.Fatalf("rolled card %+v", c)
	}
}

// 选错提交（改动和评估的版本不一致）后再选对的：第二次照样能生成计划，不被上
// 一次留下的导出副本挡住；不一致时列出差异文件，写动作为零。
func TestReleasePlanAfterMismatch(t *testing.T) {
	f := newRelFx(t)
	for i := 0; i < 2; i++ {
		p, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: strings.Repeat("d", 40), Env: "生产环境", Request: f.request()})
		if err != nil || p.Release != nil || len(p.Diff) == 0 {
			t.Fatalf("mismatch %d: %+v %v", i, p, err)
		}
	}
	if r := f.plan(); r.State != "plan" || writes(f.prog) != 0 {
		t.Fatalf("plan after mismatch %+v", r)
	}
}

// 同一次点击（同一请求编号）重复送达：只有一份计划，协作记录只有一行。
func TestReleasePlanSameRequest(t *testing.T) {
	f := newRelFx(t)
	req := f.request()
	var ids []int64
	for i := 0; i < 2; i++ {
		p, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: releaseCommit, Env: "生产环境", Request: req})
		if err != nil || p.Release == nil {
			t.Fatalf("plan %d: %+v %v", i, p, err)
		}
		ids = append(ids, p.Release.ID)
	}
	var lines int
	f.db.QueryRow("SELECT COUNT(*) FROM team_event WHERE task_id=? AND kind LIKE 'release_plan%'", f.id).Scan(&lines)
	if ids[0] != ids[1] || lines != 1 {
		t.Fatalf("plans %v, timeline lines %d", ids, lines)
	}
}
