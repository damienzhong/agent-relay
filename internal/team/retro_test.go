package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestParseRetro(t *testing.T) {
	p := ParseRetro("我看了记录。\n\n## 卡在哪\n设计稿改了 2 版，\n因为没先查鸿蒙的弹窗样式。\n\n## 做得好的\n- 研发一次就过\n- 测试没返工\n- 第三条\n- 第四条不要\n\n## 提议\n- 新规矩：画稿前先查三端系统控件\n- 升全局：gh 命令前一律加代理\n- 踩过的坑：鸿蒙麦克风权限要写 reason → 在 module.json5 里加\n- 项目知识：语音识别接口在 VoiceService\n- 偏好：无\n- 新规矩：短\n- 别的：不认\n")
	if p.Stuck != "设计稿改了 2 版，\n因为没先查鸿蒙的弹窗样式。" || len(p.Good) != 3 || p.Good[0] != "研发一次就过" {
		t.Fatalf("stuck %q good %q", p.Stuck, p.Good)
	}
	var got []string
	for _, x := range p.Props {
		got = append(got, x.Kind+map[bool]string{true: "@global"}[x.Global]+"|"+x.Text)
	}
	if strings.Join(got, ";") != "rule|画稿前先查三端系统控件;rule@global|gh 命令前一律加代理;pit|鸿蒙麦克风权限要写 reason → 在 module.json5 里加;fact|语音识别接口在 VoiceService" {
		t.Fatalf("props %q", got)
	}
	if p := ParseRetro("## 卡在哪\n无\n## 提议\n- 无"); p.Stuck != "" || len(p.Props) != 0 {
		t.Fatalf("none %+v", p)
	}
}

// 需求做完才复盘：本机算的数（派活、返工、找你、额度）、考题存下；产品成员写的
// 提议进「等你确认」，记下是这次复盘的；全部采纳只认这一次的；同一个需求只复盘一次。
func TestRetro(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("给安卓加分享到微信。")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "revise", Text: "邀请要能撤回"})
	if ids, _ := DoneNeeds(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("not done yet %v", ids)
	}
	if _, err := n.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", id); err != nil {
		t.Fatal(err)
	}
	ids, _ := DoneNeeds(n.ctx, n.db)
	if len(ids) != 1 || ids[0] != id {
		t.Fatalf("done %v", ids)
	}
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local)
	j, err := StartRetro(n.ctx, n.db, id, now)
	if err != nil || j == nil || j.Problem != "" || j.Member.ID != n.product.ID || j.Busy {
		t.Fatalf("start %+v %v", j, err)
	}
	if j.Stats.Asked != 1 || j.Stats.Outcome != "已结束" || j.Stats.Avg != nil {
		t.Fatalf("stats %+v", j.Stats)
	}
	for _, want := range []string{"给安卓加分享到微信。", "【用户】", "## 卡在哪", "## 提议", "只读不改"} {
		if !strings.Contains(j.Prompt, want) {
			t.Errorf("prompt lacks %q", want)
		}
	}
	if again, _ := StartRetro(n.ctx, n.db, id, now); again != nil {
		t.Fatal("started twice")
	}
	if ids, _ := DoneNeeds(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("still due %v", ids)
	}
	var goal, owner string
	if err := n.db.QueryRow("SELECT goal, owner FROM team_exam WHERE task_id=?", id).Scan(&goal, &owner); err != nil || goal != "给安卓加分享到微信。" || !strings.Contains(owner, "邀请要能撤回") {
		t.Fatalf("exam %q %q %v", goal, owner, err)
	}
	reply := "## 卡在哪\n设计稿返工了一次。\n## 做得好的\n- 方案清楚\n## 提议\n- 新规矩：画稿前先问清楚能不能撤回\n- 升全局：先写结论再写过程\n"
	if err := EndRetro(n.ctx, n.db, j, Ended{OK: true, Reply: reply, Credits: 1.5}, n.env.Handoff, now); err != nil {
		t.Fatal(err)
	}
	r, err := RetroOf(n.ctx, n.db, id)
	if err != nil || r.State != "done" || r.Stuck != "设计稿返工了一次。" || len(r.Good) != 1 || len(r.Proposed) != 2 || r.Proposed[1].TeamID != 0 || r.Proposed[0].TeamID != n.team.ID || r.Doc == "" {
		t.Fatalf("retro %+v %v", r, err)
	}
	if b, err := os.ReadFile(filepath.Join(n.env.Handoff, r.Doc)); err != nil || !strings.Contains(string(b), "# 复盘：") {
		t.Fatalf("doc %v %s", err, b)
	}
	text := RetroText(r)
	for _, want := range []string{"用时：", "找你：1 次", "卡在：设计稿返工了一次。", "提议 1（规矩 · 这个团队）", "提议 2（规矩 · 全局）"} {
		if !strings.Contains(text, want) {
			t.Errorf("text lacks %q:\n%s", want, text)
		}
	}
	// A proposal of another source is not taken by 全部采纳.
	Propose(n.ctx, n.db, 0, "pref", "别的提议", "", "", now)
	_, out, _ := RetroDecide(n.ctx, n.db, r.ID, true, now)
	if !strings.Contains(out, "采纳了 2 条") {
		t.Fatalf("decide %q", out)
	}
	if _, out, _ := RetroDecide(n.ctx, n.db, r.ID, false, now); !strings.Contains(out, "都处理过了") {
		t.Fatalf("again %q", out)
	}
	var waiting int
	n.db.QueryRow("SELECT COUNT(*) FROM memory WHERE state='proposed'").Scan(&waiting)
	if waiting != 1 {
		t.Fatalf("%d waiting", waiting)
	}
	// The next retro compares with this one.
	id2 := n.need("再做一个。")
	n.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", id2)
	j2, _ := StartRetro(n.ctx, n.db, id2, now)
	if j2 == nil || j2.Stats.Avg == nil || j2.Stats.Avg.N != 1 || !strings.Contains(j2.Prompt, "之前 1 个需求的平均") {
		t.Fatalf("second %+v", j2)
	}
	// A failed turn keeps the numbers.
	if err := EndRetro(n.ctx, n.db, j2, Ended{Error: "Kiro 运行出错"}, "", now); err != nil {
		t.Fatal(err)
	}
	if r2, _ := RetroOf(n.ctx, n.db, id2); r2.State != "failed" || !strings.Contains(r2.Error, "本机算的数照样在") {
		t.Fatalf("failed %+v", r2)
	}
	// Cancelled needs get none.
	id3 := n.need("取消的需求。")
	n.db.Exec("UPDATE team_task SET state='cancelled' WHERE id=?", id3)
	if ids, _ := DoneNeeds(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("cancelled due %v", ids)
	}
}

// 团队要在 IDE 里看过程时不叫醒成员：只记本机算的数。
func TestRetroSkipped(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("给安卓加分享到微信。")
	n.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", id)
	n.db.Exec("UPDATE ai_team SET ide_visible=1")
	j, err := StartRetro(n.ctx, n.db, id, time.Now())
	if err != nil || j == nil || !strings.Contains(j.Problem, "IDE") || j.Prompt != "" {
		t.Fatalf("%+v %v", j, err)
	}
	if r, _ := RetroOf(n.ctx, n.db, id); r.State != "skipped" {
		t.Fatalf("retro %+v", r)
	}
}
