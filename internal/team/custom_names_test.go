package team

import (
	"context"
	"database/sql"
	"path/filepath"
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
