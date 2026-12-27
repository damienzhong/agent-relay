package team

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/store"
)

// A member on a custom model stores the model's internal ID, may set its
// own effort, cannot bind a session, and is shown by the model's name.
func TestCustomModelMember(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "teams.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	change := func(m Member) error {
		_, err := Apply(ctx, db, Change{Action: "create", Name: "t-" + m.Name, Project: "/synthetic/" + m.Name, ModuleName: "m", Members: []Member{m}},
			func(context.Context, *sql.Tx, string, Member) error { return nil })
		return err
	}
	base := Member{Name: "server", Role: "dev", Tool: "custom", Deliverable: "build", Prompt: "deliver"}
	if err := change(base); err == nil || !strings.Contains(err.Error(), "你加的模型") {
		t.Fatalf("custom without a model: %v", err)
	}
	m := base
	m.Model, m.Effort = "cm-0123456789ab", "max"
	if err := change(m); err != nil {
		t.Fatal(err)
	}
	var tool, model, effort string
	db.QueryRow(`SELECT tool, model, effort FROM team_member WHERE name='server'`).Scan(&tool, &model, &effort)
	if tool != "custom" || model != "cm-0123456789ab" || effort != "max" {
		t.Fatalf("saved %s %s %s", tool, model, effort)
	}
	s := base
	s.Name, s.Model, s.Session = "s2", "cm-x", "11111111-2222-3333-4444-555555555555"
	if change(s) == nil {
		t.Fatal("a custom member bound a session")
	}

	names := map[string]string{"cm-0123456789ab": "DeepSeek 深度"}
	SetModelNames(func(id string) string { return names[id] })
	t.Cleanup(func() { SetModelNames(nil) })
	if got := memberLine(m); got != "DeepSeek 深度 · 强度 max · 专属会话" {
		t.Errorf("memberLine %q", got)
	}
	m.Effort = ""
	if got := memberWho(m); got != "「server」（DeepSeek 深度 · 沿用 DeepSeek 深度 的设置）" {
		t.Errorf("memberWho %q", got)
	}
	names["cm-0123456789ab"] = "DeepSeek 主力"
	if got := Assistant("custom", m.Model); got != "DeepSeek 主力" {
		t.Errorf("after rename %q", got)
	}
	if got := Assistant("custom", "cm-gone"); got != DeletedModel {
		t.Errorf("deleted %q", got)
	}
	if got := memberLine(Member{Tool: "kiro", Model: "claude-opus-5.5", Effort: "high"}); got != "Kiro · claude-opus-5.5 · high · 专属会话" {
		t.Errorf("kiro line %q", got)
	}
}

// A custom model member's budget counts its tokens only, never another
// member's credits in the same task.
func TestCustomModelBudget(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE team_run (task_id INTEGER, member_id INTEGER, tool TEXT, credits REAL, created_at INTEGER);
		INSERT INTO team_run VALUES (1, 7, 'kiro', 900, 0), (1, 8, 'custom', 4000, 0), (1, 8, 'custom', 2000, 0)`); err != nil {
		t.Fatal(err)
	}
	env := Env{}
	m := Member{ID: 8, Name: "服务端", Tool: "custom", PerTask: 10000}
	if p := budgetProblem(context.Background(), db, 1, m, env); p != "" {
		t.Fatalf("6000 of 10000 tokens: %q", p)
	}
	m.PerTask = 6000
	if p := budgetProblem(context.Background(), db, 1, m, env); !strings.Contains(p, "已用 6000 tokens") || !strings.Contains(p, "上限 6000 tokens") {
		t.Fatalf("at the limit: %q", p)
	}
}
