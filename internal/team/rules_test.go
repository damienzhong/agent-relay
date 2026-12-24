package team

import (
	"context"
	"strings"
	"testing"
	"time"
)

// 建团队时确认的项目知识和规矩：派活的提示词里带上；没有就不加这几节。
func TestRulesInPrompt(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("给安卓加分享到微信。")
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || strings.Contains(j.Prompt, "## 规矩") || len(j.Memories) != 0 {
		t.Fatalf("no rules %q %v", problem, err)
	}
	tx, _ := n.db.Begin()
	rs, err := cleanRules([]Rule{{Kind: "fact", Text: " 技术：Java · Maven "}, {Kind: "rule", Text: "回测一律用 PIT 票池", Source: "AGENTS.md"}, {Kind: "rule", Text: "  "}})
	if err != nil || len(rs) != 2 {
		t.Fatalf("clean %+v %v", rs, err)
	}
	if err := saveRules(n.ctx, tx, n.team.ID, rs); err != nil {
		t.Fatal(err)
	}
	tx.Commit()
	j, _, _ = Prepare(n.ctx, n.db, n.env, id, 0)
	if !strings.Contains(j.Prompt, "## 项目情况\n- 技术：Java · Maven") || !strings.Contains(j.Prompt, "## 规矩（主人定的，照着做）\n- 回测一律用 PIT 票池（AGENTS.md）") || len(j.Memories) != 2 {
		t.Fatalf("prompt:\n%s", j.Prompt)
	}
	if _, err := cleanRules(make([]Rule, 31)); err == nil {
		t.Fatal("31 accepted")
	}
	if _, err := cleanRules([]Rule{{Kind: "rule", Text: strings.Repeat("长", 301)}}); err == nil {
		t.Fatal("301 runes accepted")
	}
}

// 记忆：主人加的是「你定的」、马上生效；同一条不重复；改了还是主人的；删了就不再带上。
// 提议的不带上，采纳后才带；全局的所有团队都带，团队的只给自己。按谁教的排：你定的在前。
func TestMemories(t *testing.T) {
	n := newNeedFx(t, false)
	now := time.Date(2026, 12, 24, 10, 0, 0, 0, time.Local)
	add := func(team int64, kind, text string) int64 {
		t.Helper()
		id, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "add", TeamID: team, Kind: kind, Text: text}, now)
		if err != nil {
			t.Fatalf("add %q: %v", text, err)
		}
		return id
	}
	g := add(0, "rule", "不在生产上建账号、写数据")
	add(n.team.ID, "pit", "新 worktree 打鸿蒙包先拷 .sign 配置")
	add(0, "pref", "汇报先写结论")
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "add", Kind: "rule", Text: " 不在生产上建账号、写数据。"}, now); err != ErrSame {
		t.Fatalf("same %v", err)
	}
	for _, bad := range []MemoryChange{{Action: "add", Kind: "secret", Text: "x"}, {Action: "add", Kind: "rule", Text: ""}, {Action: "add", Kind: "rule", Text: "a\nb"}, {Action: "add", Kind: "rule", Text: "x", TeamID: 999}, {Action: "boom"}} {
		if _, err := ChangeMemory(n.ctx, n.db, bad, now); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	// A proposal is not carried until accepted.
	p, err := Propose(n.ctx, n.db, n.team.ID, "rule", "画稿前先查三端系统控件", "鸿蒙权限弹窗改了 4 轮", "复盘 T-3", now)
	if err != nil || p == 0 {
		t.Fatalf("propose %d %v", p, err)
	}
	if again, _ := Propose(n.ctx, n.db, n.team.ID, "rule", "画稿前先查三端系统控件", "", "", now); again != 0 {
		t.Fatal("proposed twice")
	}
	ms, _ := CarriedMemories(n.ctx, n.db, n.team.ID, MemoryBudget)
	if len(ms) != 3 || ms[0].ID != g || ms[1].Kind != "pref" || ms[2].Kind != "pit" {
		t.Fatalf("carried %+v", ms)
	}
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "accept", ID: p}, now); err != nil {
		t.Fatal(err)
	}
	ms, _ = CarriedMemories(n.ctx, n.db, n.team.ID, MemoryBudget)
	if len(ms) != 4 || ms[0].ID != g || ms[1].ID != p || ms[1].Origin != "confirmed" {
		t.Fatalf("after accept %+v", ms)
	}
	// Another team gets the global ones only.
	if other, _ := CarriedMemories(n.ctx, n.db, n.team.ID+100, MemoryBudget); len(other) != 2 {
		t.Fatalf("other team %+v", other)
	}
	// Budget: the last ones are left out.
	if few, _ := CarriedMemories(n.ctx, n.db, n.team.ID, 20); len(few) != 1 || few[0].ID != g {
		t.Fatalf("budget %+v", few)
	}
	// Edit, forget; a receipt counts the uses.
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "edit", ID: p, Kind: "rule", Text: "画稿前先查 iOS、安卓、鸿蒙的系统控件"}, now); err != nil {
		t.Fatal(err)
	}
	if err := Receipt(n.ctx, n.db, "run", 7, ms); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "forget", ID: g}, now); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "forget", ID: g}, now); err == nil {
		t.Fatal("forgot twice")
	}
	all, _ := Memories(n.ctx, n.db)
	var edited Rule
	for _, m := range all {
		if m.ID == g {
			t.Fatal("a forgotten one is listed")
		}
		if m.ID == p {
			edited = m
		}
	}
	if edited.Origin != "owner" || edited.Uses != 1 || !strings.Contains(edited.Text, "鸿蒙") {
		t.Fatalf("edited %+v", edited)
	}
	var receipts int
	n.db.QueryRow("SELECT COUNT(*) FROM memory_receipt WHERE what='run' AND ref=7").Scan(&receipts)
	if receipts != 4 {
		t.Fatalf("%d receipts", receipts)
	}
	// Rejected proposals are gone.
	q, _ := Propose(n.ctx, n.db, 0, "pref", "界面文案用口语", "", "", now)
	ChangeMemory(n.ctx, n.db, MemoryChange{Action: "reject", ID: q}, now)
	if ms, _ := CarriedMemories(n.ctx, n.db, n.team.ID, MemoryBudget); len(ms) != 3 {
		t.Fatalf("after reject %+v", ms)
	}
}

// 对话里说「记住：……」：记成全局规矩，主人的原话留着；重复的不再记。
func TestRemember(t *testing.T) {
	n := newNeedFx(t, false)
	now := time.Now()
	out, err := Remember(n.ctx, n.db, "gh 命令走本机代理 127.0.0.1:7890", "记住：gh 命令走本机代理 127.0.0.1:7890", now)
	if err != nil || !strings.Contains(out, "全局规矩") {
		t.Fatalf("%q %v", out, err)
	}
	if out, _ := Remember(n.ctx, n.db, "gh 命令走本机代理 127.0.0.1:7890。", "", now); !strings.Contains(out, "已经记着了") {
		t.Fatalf("again %q", out)
	}
	if out, _ := Remember(n.ctx, n.db, strings.Repeat("长", 301), "", now); !strings.Contains(out, "没记下") {
		t.Fatalf("long %q", out)
	}
	ms, _ := Memories(n.ctx, n.db)
	if len(ms) != 1 || ms[0].TeamID != 0 || ms[0].Origin != "owner" || ms[0].Source != "你在对话里说的" || !strings.HasPrefix(ms[0].Quote, "记住：") {
		t.Fatalf("memories %+v", ms)
	}
}

// 每次改记忆后叫一次回调（App 用它把全局规矩写到 ~/.kiro/steering）；没改成的不叫。GlobalRules 只要全局、生效、你定或确认过的规矩。
func TestMemoryHookAndGlobalRules(t *testing.T) {
	n := newNeedFx(t, false)
	calls := 0
	OnMemoryChange(func(context.Context) { calls++ })
	defer OnMemoryChange(nil)
	now := time.Now()
	if _, err := Remember(n.ctx, n.db, "不在生产上建账号", "", now); err != nil {
		t.Fatal(err)
	}
	Remember(n.ctx, n.db, "不在生产上建账号", "", now)
	if _, err := Propose(n.ctx, n.db, 0, "rule", "AI 提议的", "", "", now); err != nil {
		t.Fatal(err)
	}
	if _, err := ChangeMemory(n.ctx, n.db, MemoryChange{Action: "add", Kind: "pref", Text: "先写结论"}, now); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls %d", calls)
	}
	rs, err := GlobalRules(n.ctx, n.db)
	if err != nil || len(rs) != 1 || rs[0].Text != "不在生产上建账号" {
		t.Fatalf("global rules %+v %v", rs, err)
	}
}
