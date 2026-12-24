package team

import (
	"strings"
	"testing"
	"time"
)

func TestParseCheck(t *testing.T) {
	krs := []KR{{ID: 1, Name: "接口错误率", Op: "<", Target: 0.1, Unit: "%"}, {ID: 2, Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"},
		{ID: 3, Name: "P95 延迟", Op: "<", Target: 600, Unit: "ms"}, {ID: 4, Name: "支付失败率", Op: "<", Target: 1, Unit: "%"}}
	reply := "我查了日志和监控。\n\n## 读数\n- 接口错误率：0.06（比上周降了 0.02）\n- 闪退率: 0.31%（鸿蒙 Mate 60 占 8 成）\n* p95 延迟：读不到（监控面板要登录）\n- 别的指标：12\n\n## 结论\n闪退率越线，\n像是中文文件名编码问题。\n\n## 建议\n无\n"
	rs, sum, adv := ParseCheck(reply, krs)
	if len(rs) != 4 {
		t.Fatalf("readings %+v", rs)
	}
	if rs[0].Value == nil || *rs[0].Value != 0.06 || rs[0].Over || rs[0].Note != "比上周降了 0.02" {
		t.Fatalf("接口错误率 %+v", rs[0])
	}
	if rs[1].Value == nil || *rs[1].Value != 0.31 || !rs[1].Over || rs[1].Note != "鸿蒙 Mate 60 占 8 成" {
		t.Fatalf("闪退率 %+v", rs[1])
	}
	if rs[2].Value != nil || !strings.Contains(rs[2].Note, "监控面板要登录") || rs[2].Over {
		t.Fatalf("P95 %+v", rs[2])
	}
	if rs[3].Value != nil || rs[3].Note != "这次没有读到" {
		t.Fatalf("支付失败率 %+v", rs[3])
	}
	if sum != "闪退率越线，\n像是中文文件名编码问题。" || adv != "" {
		t.Fatalf("sum %q adv %q", sum, adv)
	}
	// No sections at all: nothing read.
	rs, sum, _ = ParseCheck("接口错误率：0.06", krs)
	if rs[0].Value != nil || sum != "" {
		t.Fatalf("no sections %+v %q", rs[0], sum)
	}
}

// 到点才算到期：每种检查取最近一个已过的时刻；查过的、保存目标之前的、
// 过了 6 小时的都不算；暂停的不算；下一次取最早的那个。
func TestDues(t *testing.T) {
	f := newWorkFx(t)
	loc := time.Local
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) } // 12-21 is a Monday
	l := DefaultLong("线上稳定")
	l.KRs = []KR{{Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"}}
	if err := f.long("edit", &l); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE team_goal SET updated_at=?", at(20, 12, 0).UnixMilli())
	dues, next, err := Dues(f.ctx, f.db, at(21, 8, 0))
	if err != nil || len(dues) != 0 || !next.Equal(at(21, 9, 0)) {
		t.Fatalf("before 09:00: %v %v %v", dues, next, err)
	}
	dues, next, _ = Dues(f.ctx, f.db, at(21, 9, 6))
	if len(dues) != 2 || dues[0].Kind != "daily" || !dues[0].At.Equal(at(21, 9, 0)) || dues[1].Kind != "weekly" || !dues[1].At.Equal(at(21, 9, 5)) || !next.Equal(at(22, 9, 0)) {
		t.Fatalf("09:06: %+v %v", dues, next)
	}
	// Recorded once: a second wake finds nothing.
	ts, _ := List(f.ctx, f.db)
	c := &LongCheck{Kind: "daily", At: dues[0].At, Team: ts[0], Member: ts[0].Modules[0].Members[0]}
	if ok, err := StartCheck(f.ctx, f.db, c, at(21, 9, 6)); !ok || err != nil {
		t.Fatalf("start %v %v", ok, err)
	}
	if ok, _ := StartCheck(f.ctx, f.db, c, at(21, 9, 7)); ok {
		t.Fatal("started twice")
	}
	if dues, _, _ = Dues(f.ctx, f.db, at(21, 9, 7)); len(dues) != 1 || dues[0].Kind != "weekly" {
		t.Fatalf("after the daily one %+v", dues)
	}
	// Too late to make up; saved after the time; paused.
	if dues, _, _ = Dues(f.ctx, f.db, at(21, 15, 6)); len(dues) != 0 {
		t.Fatalf("15:06 %+v", dues)
	}
	f.exec("UPDATE team_goal SET updated_at=?", at(22, 9, 30).UnixMilli())
	if dues, _, _ = Dues(f.ctx, f.db, at(22, 10, 0)); len(dues) != 0 {
		t.Fatalf("saved after 09:00 %+v", dues)
	}
	f.exec("UPDATE team_goal SET paused=1")
	if dues, next, _ = Dues(f.ctx, f.db, at(23, 9, 1)); len(dues) != 0 || !next.IsZero() {
		t.Fatalf("paused %+v %v", dues, next)
	}
}

// 查完：读数写进关键结果（读不到的保留上次的），越线计数，汇报能在团队里看到；
// 目标值中途改了，这次读数就不写进去。
func TestEndCheck(t *testing.T) {
	f := newWorkFx(t)
	l := DefaultLong("线上稳定")
	l.KRs = []KR{{Name: "接口错误率", Op: "<", Target: 0.1, Unit: "%"}, {Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"}}
	if err := f.long("edit", &l); err != nil {
		t.Fatal(err)
	}
	f.exec("UPDATE team_kr SET value=0.07,read_at=1,note='上次' WHERE name='接口错误率'")
	f.exec("UPDATE team_goal SET updated_at=0")
	now := time.Date(2026, 12, 21, 9, 1, 0, 0, time.Local)
	dues, _, _ := Dues(f.ctx, f.db, now)
	c, err := PrepareCheck(f.ctx, f.db, dues[0], 0)
	if err != nil || c == nil || c.Problem != "" || c.Member.ID == 0 {
		t.Fatalf("prepare %+v %v", c, err)
	}
	for _, want := range []string{"长期目标：线上稳定", "- 闪退率：目标 低于 0.2%", "上次读数 0.07%", "只读不改", "## 读数", "## 结论", "## 建议"} {
		if !strings.Contains(c.Prompt, want) {
			t.Errorf("prompt lacks %q:\n%s", want, c.Prompt)
		}
	}
	if ok, _ := StartCheck(f.ctx, f.db, c, now); !ok {
		t.Fatal("not started")
	}
	rep, err := EndCheck(f.ctx, f.db, c, Ended{OK: true, Credits: 0.3, Reply: "## 读数\n- 闪退率：0.31\n## 结论\n闪退率越线。\n## 建议\n交给研发查导出页。"}, now.Add(3*time.Minute))
	if err != nil || rep.State != "done" || rep.Over != 1 || rep.Advice != "交给研发查导出页。" {
		t.Fatalf("end %+v %v", rep, err)
	}
	f.reload()
	ks := f.team.Long.KRs
	if *ks[0].Value != 0.07 || ks[0].Note != "上次" || ks[1].Value == nil || *ks[1].Value != 0.31 || !ks[1].Over() {
		t.Fatalf("key results %+v %+v", ks[0], ks[1])
	}
	if rs := f.team.Long.Reports; len(rs) != 1 || rs[0].Summary != "闪退率越线。" || rs[0].Credits != 0.3 {
		t.Fatalf("reports %+v", rs)
	}
	text := CheckText(f.team.Name, rep, time.Local)
	for _, want := range []string{"每日检查（12-21 09:00）", "闪退率 0.31%，越线（目标 低于 0.2%）", "接口错误率：读不到（这次没有读到）", "建议：交给研发查导出页。", "用了 0.3 额度"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// Unformatted reply: failed, nothing written; a changed target keeps
	// the reading out.
	c.At = c.At.Add(24 * time.Hour)
	StartCheck(f.ctx, f.db, c, now.Add(24*time.Hour))
	if rep, _ := EndCheck(f.ctx, f.db, c, Ended{OK: true, Reply: "都好。"}, now.Add(24*time.Hour)); rep.State != "failed" || !strings.Contains(rep.Error, "没有按格式") {
		t.Fatalf("unformatted %+v", rep)
	}
	c.At = c.At.Add(24 * time.Hour)
	StartCheck(f.ctx, f.db, c, now.Add(48*time.Hour))
	f.exec("UPDATE team_kr SET target=0.5 WHERE name='闪退率'")
	EndCheck(f.ctx, f.db, c, Ended{OK: true, Reply: "## 读数\n- 闪退率：0.4\n"}, now.Add(48*time.Hour))
	f.reload()
	if v := f.team.Long.KRs[1].Value; v == nil || *v != 0.31 {
		t.Fatalf("a reading of the old target was written: %v", v)
	}
	// A check left running by a previous process ends failed.
	c.At = c.At.Add(24 * time.Hour)
	StartCheck(f.ctx, f.db, c, now.Add(72*time.Hour))
	if err := RecoverChecks(f.ctx, f.db, now.Add(73*time.Hour)); err != nil {
		t.Fatal(err)
	}
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_check WHERE state='running'").Scan(&n)
	if n != 0 {
		t.Fatalf("%d still running", n)
	}
}

// 没法查的情况：没有成员、要在 IDE 里看、每日检查却没有关键结果、额度到了。
func TestPrepareCheckProblems(t *testing.T) {
	f := newWorkFx(t)
	l := DefaultLong("线上稳定")
	if err := f.long("edit", &l); err != nil {
		t.Fatal(err)
	}
	d := Due{Team: f.team.ID, Kind: "daily", At: time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)}
	if c, _ := PrepareCheck(f.ctx, f.db, d, 0); c == nil || !strings.Contains(c.Problem, "没有关键结果") {
		t.Fatalf("no key results %+v", c)
	}
	if c, _ := PrepareCheck(f.ctx, f.db, Due{Team: f.team.ID, Kind: "weekly", At: d.At}, 0); c == nil || c.Problem != "" {
		t.Fatalf("a weekly summary needs none %+v", c)
	}
	f.exec("UPDATE ai_team SET ide_visible=1")
	if c, _ := PrepareCheck(f.ctx, f.db, Due{Team: f.team.ID, Kind: "weekly", At: d.At}, 0); c == nil || !strings.Contains(c.Problem, "IDE") {
		t.Fatalf("ide visible %+v", c)
	}
	f.exec("UPDATE ai_team SET ide_visible=0")
	f.exec("UPDATE team_member SET daily=1 WHERE id=?", f.dev.ID)
	f.exec(`INSERT INTO team_check(team_id,member_id,kind,due_at,state,started_at,credits) VALUES(?,?,'weekly',1,'done',10,1.5)`, f.team.ID, f.dev.ID)
	// The first member checks (服务端研发 here); its tool is codex, whose
	// budget is not credits.
	c, _ := PrepareCheck(f.ctx, f.db, Due{Team: f.team.ID, Kind: "weekly", At: d.At}, 0)
	if c == nil || c.Member.ID != f.dev.ID || c.Problem != "" {
		t.Fatalf("codex budget %+v", c)
	}
	f.exec("UPDATE team_member SET tool='kiro',model='m' WHERE id=?", f.dev.ID)
	if c, _ := PrepareCheck(f.ctx, f.db, Due{Team: f.team.ID, Kind: "weekly", At: d.At}, 0); c == nil || !strings.Contains(c.Problem, "每日上限") {
		t.Fatalf("budget %+v", c)
	}
	f.exec("PRAGMA foreign_keys=OFF")
	f.exec("DELETE FROM team_member")
	if c, _ := PrepareCheck(f.ctx, f.db, Due{Team: f.team.ID, Kind: "weekly", At: d.At}, 0); c == nil || !strings.Contains(c.Problem, "还没有成员") {
		t.Fatalf("no member %+v", c)
	}
	f.exec("UPDATE team_goal SET paused=1")
	if c, _ := PrepareCheck(f.ctx, f.db, d, 0); c != nil {
		t.Fatalf("paused %+v", c)
	}
}

func (f *workFx) exec(q string, args ...any) {
	f.t.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.t.Fatalf("%s: %v", q, err)
	}
}
