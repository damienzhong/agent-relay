package team

import (
	"strings"
	"testing"
)

// 建团队时确认的项目知识和规矩：派活的提示词里带上；没有就不加这两节。
func TestRulesInPrompt(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("给安卓加分享到微信。")
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || strings.Contains(j.Prompt, "## 项目规矩") {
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
	if !strings.Contains(j.Prompt, "## 项目情况（建团队时主人确认过）\n- 技术：Java · Maven") || !strings.Contains(j.Prompt, "## 项目规矩（建团队时主人确认过，照着做）\n- 回测一律用 PIT 票池（AGENTS.md）") {
		t.Fatalf("prompt:\n%s", j.Prompt)
	}
	if _, err := cleanRules(make([]Rule, 31)); err == nil {
		t.Fatal("31 accepted")
	}
	if _, err := cleanRules([]Rule{{Kind: "rule", Text: strings.Repeat("长", 301)}}); err == nil {
		t.Fatal("301 runes accepted")
	}
}
