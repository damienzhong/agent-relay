package team

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestParseKR(t *testing.T) {
	cases := []struct {
		in     string
		ok     bool
		name   string
		op     string
		target float64
		unit   string
	}{
		{"以后支付失败率也盯一下，超过 1% 就告诉我", false, "", "", 0, ""},
		{"以后也盯一下支付失败率，支付失败率超过 1% 就告诉我", true, "支付失败率", "<=", 1, "%"},
		{"支付失败率超过1%就告诉我", true, "支付失败率", "<=", 1, "%"},
		{"日活低于 5000 告诉我", true, "日活", ">=", 5000, ""},
		{"帮我盯着 P95 延迟，不超过 800ms", false, "", "", 0, ""},
		{"P95 延迟不超过 800ms", true, "P95 延迟", "<=", 800, "ms"},
		{"崩溃次数 < 3 次", true, "崩溃次数", "<", 3, "次"},
		{"好的", false, "", "", 0, ""},
		{"超过 1% 告诉我", false, "", "", 0, ""},
	}
	for _, c := range cases {
		k, ok := ParseKR(c.in)
		if ok != c.ok || ok && (k.Name != c.name || k.Op != c.op || k.Target != c.target || k.Unit != c.unit) {
			t.Errorf("%q: %v %+v", c.in, ok, k)
		}
	}
}

// opsFx is a long-term team (运维) beside the need fixture's team (研发,
// with its product member), in the same project, with one over-the-line
// daily check reported.
func opsFx(t *testing.T) (*needFx, int64, int64) {
	n := newNeedFx(t, false)
	if _, err := Apply(n.ctx, n.db, Change{Action: "create", Name: "运维", Project: n.env.Places.Project, Handoff: n.env.Handoff, ModuleName: "运维",
		Members: []Member{{Name: "运维", Role: "custom", Tool: "kiro", Deliverable: "检查报告", Prompt: "盯线上", Model: "m"}}}, n.ok); err != nil {
		t.Fatal(err)
	}
	var ops int64
	n.db.QueryRow("SELECT id FROM ai_team WHERE name='运维'").Scan(&ops)
	ts, _ := List(n.ctx, n.db)
	var rev int64
	for _, x := range ts {
		if x.ID == ops {
			rev = x.Revision
		}
	}
	l := DefaultLong("线上稳定")
	l.KRs = []KR{{Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"}}
	if _, err := Apply(n.ctx, n.db, Change{Action: "long", TeamID: ops, Revision: rev, Long: &l}, n.ok); err != nil {
		t.Fatal(err)
	}
	at := time.Date(2026, 12, 21, 9, 0, 0, 0, time.Local)
	r, err := n.db.Exec(`INSERT INTO team_check(team_id,member_id,kind,due_at,state,started_at,ended_at,readings,summary,advice,over)
 VALUES(?,0,'daily',?,'done',?,?,?,'闪退率越线，像是中文文件名编码问题。','交给研发查导出页。',1)`, ops, at.UnixMilli(), at.UnixMilli(), at.UnixMilli(),
		`[{"kr":1,"name":"闪退率","op":"<","target":0.2,"unit":"%","value":0.31,"note":"鸿蒙 Mate 60","over":true}]`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return n, ops, id
}

// 交给研发：在同一个项目的研发团队（有产品成员）里建一个需求，内容带上越线的
// 读数、结论和建议；只认第一次点的；先不管也只认一次。
func TestCheckDecide(t *testing.T) {
	n, ops, id := opsFx(t)
	envOf := func(context.Context, int64) (Env, error) { return n.env, nil }
	c, err := CardOf(n.ctx, n.db, id, time.Local)
	if err != nil || !c.Over || c.Decided || c.Title != "运维 · 每日检查" || !strings.Contains(c.Text, "闪退率 0.31%，越线") || strings.Contains(c.Text, "每日检查（") {
		t.Fatalf("card %+v %v", c, err)
	}
	// 团队之间交接先问你：卡片写明交给哪个研发团队，点了才交。
	if c.To != "合成团队" || !strings.Contains(c.Text, "要不要交给研发团队「合成团队」？") {
		t.Fatalf("ask %+v", c)
	}
	title, text, err := CheckDecide(n.ctx, n.db, id, CheckToDev, "ev-1", envOf)
	if err != nil || title != "运维 · 每日检查" || !strings.Contains(text, "已交给研发团队「合成团队」：T-") || !strings.Contains(text, "产品与设计先出方案") {
		t.Fatalf("to dev %q %q %v", title, text, err)
	}
	var task int64
	var decision string
	n.db.QueryRow("SELECT need_task,decision FROM team_check WHERE id=?", id).Scan(&task, &decision)
	w := n.state(task, "ready")
	if decision != "dev" || w.TeamID != n.team.ID || w.Step.MemberID != n.product.ID {
		t.Fatalf("need %+v decision %q", w, decision)
	}
	for _, want := range []string{"长期团队「运维」12-21 09:00的每日检查发现的问题", "越线：闪退率 0.31%（目标 低于 0.2%）：鸿蒙 Mate 60", "建议：交给研发查导出页。"} {
		if !strings.Contains(w.Goal, want) {
			t.Errorf("goal lacks %q:\n%s", want, w.Goal)
		}
	}
	// Again, or 先不管 after it: the first answer stands.
	if _, text, _ := CheckDecide(n.ctx, n.db, id, CheckToDev, "ev-2", envOf); !strings.Contains(text, "已经交给研发了（"+Code(task)+"）") {
		t.Fatalf("again %q", text)
	}
	if _, text, _ := CheckDecide(n.ctx, n.db, id, CheckSkip, "ev-3", envOf); !strings.Contains(text, "已经交给研发了") {
		t.Fatalf("skip after %q", text)
	}
	var needs int
	n.db.QueryRow("SELECT COUNT(*) FROM team_task WHERE source_kind='need'").Scan(&needs)
	if needs != 1 {
		t.Fatalf("%d needs", needs)
	}
	if c, _ := CardOf(n.ctx, n.db, id, time.Local); !c.Decided || strings.Contains(c.Text, "要不要交给") {
		t.Fatal("card not decided")
	}
	if rs, _ := Reports(n.ctx, n.db, ops, 5); rs[0].Decision != "dev" || rs[0].NeedTask != task || rs[0].NeedTeam != n.team.ID {
		t.Fatalf("report %+v", rs[0])
	}
	// 先不管 on another report.
	n.db.Exec("UPDATE team_check SET decision='',need_task=0 WHERE id=?", id)
	if _, text, _ := CheckDecide(n.ctx, n.db, id, CheckSkip, "ev-4", envOf); !strings.Contains(text, "这次先不管") {
		t.Fatalf("skip %q", text)
	}
	if _, text, _ := CheckDecide(n.ctx, n.db, id, CheckSkip, "ev-5", envOf); !strings.Contains(text, "选了先不管") {
		t.Fatalf("skip again %q", text)
	}
}

// 没有研发团队时说清楚，不建需求。
func TestCheckDecideNoDevTeam(t *testing.T) {
	n, _, id := opsFx(t)
	n.db.Exec("UPDATE team_member SET role='dev' WHERE role='product'")
	n.db.Exec("UPDATE team_check SET decision='' WHERE id=?", id)
	_, text, err := CheckDecide(n.ctx, n.db, id, CheckToDev, "ev-1", func(context.Context, int64) (Env, error) { return n.env, nil })
	if err != nil || !strings.Contains(text, "还没有能接需求的研发团队") {
		t.Fatalf("%q %v", text, err)
	}
	if c, _ := CardOf(n.ctx, n.db, id, time.Local); c.To != "" || !strings.Contains(c.Text, "先回电脑建一个") {
		t.Fatalf("card %+v", c)
	}
	var d string
	n.db.QueryRow("SELECT decision FROM team_check WHERE id=?", id).Scan(&d)
	if d != "" {
		t.Fatalf("decision %q", d)
	}
}

// 长按汇报回复：认出要盯的数就加进长期目标；已经有的、认不出的说明怎么办；
// 撤回只撤这张汇报加的、还没读过数的那一项。
func TestCheckWord(t *testing.T) {
	n, ops, id := opsFx(t)
	title, text, err := CheckWord(n.ctx, n.db, id, "以后支付失败率超过 1% 也告诉我")
	if err != nil || title != "运维 · 长期目标" || !strings.Contains(text, "加了一项：支付失败率，目标 不高于 1%") || !strings.Contains(text, "撤回") {
		t.Fatalf("add %q %q %v", title, text, err)
	}
	krs := func() []KR {
		ls, _ := longs(n.ctx, n.db)
		return ls[ops].KRs
	}
	if ks := krs(); len(ks) != 2 || ks[1].Name != "支付失败率" || ks[1].Op != "<=" || ks[1].Target != 1 || ks[1].Unit != "%" {
		t.Fatalf("key results %+v", ks)
	}
	if _, text, _ := CheckWord(n.ctx, n.db, id, "支付失败率超过 2% 告诉我"); !strings.Contains(text, "已经在盯了") {
		t.Fatalf("exists %q", text)
	}
	if _, text, _ := CheckWord(n.ctx, n.db, id, "好的谢谢"); !strings.Contains(text, "没认出要盯哪个数") {
		t.Fatalf("unknown %q", text)
	}
	if _, text, _ := CheckWord(n.ctx, n.db, id, "撤回"); !strings.Contains(text, "已撤回「支付失败率」") || len(krs()) != 1 {
		t.Fatalf("undo %q %+v", text, krs())
	}
	if _, text, _ := CheckWord(n.ctx, n.db, id, "撤回。"); !strings.Contains(text, "没有加过") {
		t.Fatalf("undo twice %q", text)
	}
	// Read already: not taken back on the phone.
	CheckWord(n.ctx, n.db, id, "日活低于 5000 告诉我")
	n.db.Exec("UPDATE team_kr SET value=6000 WHERE name='日活'")
	if _, text, _ := CheckWord(n.ctx, n.db, id, "撤回"); !strings.Contains(text, "已经读过数了") || len(krs()) != 2 {
		t.Fatalf("undo read %q", text)
	}
	// The goal is full.
	for i := 0; i < 6; i++ {
		n.db.Exec("INSERT INTO team_kr(team_id,name,op,target,pos) VALUES(?,?,'<',1,9)", ops, "x"+string(rune('a'+i)))
	}
	if _, text, _ := CheckWord(n.ctx, n.db, id, "退款率超过 2% 告诉我"); !strings.Contains(text, "已经有 8 项") {
		t.Fatalf("full %q", text)
	}
	if _, text, _ := CheckWord(n.ctx, n.db, 999, "x"); !strings.Contains(text, "找不到这次汇报") {
		t.Fatalf("gone %q", text)
	}
}

// 证据 ▾（⑯）：每个读数和它怎么读的；升级前没记证据的说清楚；回复里的「## 证据」
// 遮掉像密钥的内容后存下；检查提示词要它写证据。都不调用 AI。
func TestCheckProof(t *testing.T) {
	n, _, id := opsFx(t)
	title, text, err := CheckProof(n.ctx, n.db, id)
	if err != nil || title != "运维 · 每日检查 · 证据" || !strings.Contains(text, "**闪退率**：0.31%（鸿蒙 Mate 60）") || !strings.Contains(text, "没写每个数是从哪读的") || !strings.Contains(text, "看会话") {
		t.Fatalf("no evidence %q %q %v", title, text, err)
	}
	reply := "查完了。\n\n## 读数\n- 闪退率：0.31（鸿蒙）\n\n## 结论\n越线。\n\n## 建议\n无\n\n## 证据\n- 闪退率：跑了 `crashstat --day`，输出 0.31%\n- token=sk-abcdefghijklmnopqrstuvwxyz0123456789\n"
	ev := ReplyEvidence(reply)
	if !strings.Contains(ev, "crashstat --day") || strings.Contains(ev, "sk-abcdefghijklmnopqrstuvwxyz0123456789") {
		t.Fatalf("evidence %q", ev)
	}
	if ReplyEvidence("## 证据\n无\n") != "" || ReplyEvidence("## 读数\n- 闪退率：1\n") != "" {
		t.Fatal("empty evidence kept")
	}
	n.db.Exec("UPDATE team_check SET evidence=? WHERE id=?", ev, id)
	if _, text, _ := CheckProof(n.ctx, n.db, id); !strings.Contains(text, "**它怎么读的**") || !strings.Contains(text, "crashstat --day") {
		t.Fatalf("evidence shown %q", text)
	}
	if _, text, _ := CheckProof(n.ctx, n.db, id+100); !strings.Contains(text, "找不到这次汇报") {
		t.Fatalf("missing %q", text)
	}
	if p := checkPrompt(&LongCheck{Kind: "daily", At: time.Now(), Team: Team{Name: "运维"}, Member: Member{Name: "运维"}, Long: Long{Goal: "稳"}}, nil); !strings.Contains(p, "## 证据") {
		t.Fatalf("prompt %q", p)
	}
}
