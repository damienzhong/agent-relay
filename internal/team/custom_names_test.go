package team

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/store"
)

// The members list of 插一句话 shows a custom model member by the model's
// name, like the cards (第 6 版: 用的地方一律写名字), and a deleted model
// as 已删除的 AI 助手.
func TestMembersListNamesCustomModels(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "teams.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := Apply(ctx, db, Change{Action: "create", Name: "合成", Project: "/synthetic/names", ModuleName: "m", Members: []Member{
		{Name: "研发", Role: "dev", Tool: "custom", Model: "cm-aaaaaaaaaaaa", Deliverable: "d", Prompt: "p"},
		{Name: "验收", Role: "qa", Tool: "custom", Model: "cm-gone", Deliverable: "d", Prompt: "p"},
		{Name: "产品", Role: "product", Tool: "codex", Deliverable: "d", Prompt: "p"},
	}}, func(context.Context, *sql.Tx, string, Member) error { return nil }); err != nil {
		t.Fatal(err)
	}
	SetModelNames(func(id string) string { return map[string]string{"cm-aaaaaaaaaaaa": "DeepSeek 主力"}[id] })
	t.Cleanup(func() { SetModelNames(nil) })
	ms, err := Members(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, m := range ms {
		got[m.Name] = m.Tool
	}
	if got["研发"] != "DeepSeek 主力" || got["验收"] != DeletedModel || got["产品"] != "Codex" {
		t.Errorf("tools shown %v", got)
	}
	if (Member{Tool: "custom", Model: "cm-aaaaaaaaaaaa", Effort: "low"}).ModelText() != "强度 low" ||
		(Member{Tool: "claude", Effort: "high"}).ModelText() != "默认模型 · high" {
		t.Error("ModelText of a custom or a Claude Code member")
	}
}

// A custom model has no IDE: in a team that wants the work seen in the
// IDE, a member on one cannot take work, and the reason names the model
// and the two ways out (design 第 3 版, 第 4 版 07). A Kiro member there,
// and a custom member in another team, are not held back by it.
func TestCustomMemberInIDEVisibleTeam(t *testing.T) {
	ctx := context.Background()
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE ai_team (id INTEGER PRIMARY KEY, ide_visible INTEGER);
		CREATE TABLE team_task (id INTEGER PRIMARY KEY, team_id INTEGER);
		INSERT INTO ai_team VALUES (1, 1), (2, 0);
		INSERT INTO team_task VALUES (10, 1), (20, 2)`); err != nil {
		t.Fatal(err)
	}
	SetModelNames(func(id string) string { return map[string]string{"cm-aaaaaaaaaaaa": "DeepSeek 主力"}[id] })
	t.Cleanup(func() { SetModelNames(nil) })
	custom := Member{Name: "研发", Tool: "custom", Model: "cm-aaaaaaaaaaaa"}
	got := memberCheck(ctx, db, Env{}, 10, custom)
	if got != CustomNoIDE("DeepSeek 主力") || !strings.Contains(got, "团队设置") || !strings.Contains(got, "换成 Kiro") {
		t.Errorf("custom member in an IDE team: %q", got)
	}
	if got := memberCheck(ctx, db, Env{}, 10, Member{Name: "研发", Tool: "kiro"}); got != "" {
		t.Errorf("Kiro member in an IDE team: %q", got)
	}
	if got := memberCheck(ctx, db, Env{}, 20, custom); got != "" {
		t.Errorf("custom member in a background team: %q", got)
	}
}
