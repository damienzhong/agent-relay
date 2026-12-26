package team

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/policy"
	"agentrelay/internal/store"
)

func TestRoleIsolation(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	run := filepath.Join(root, "run")
	env := policy.Env{Home: root, AppDataDir: filepath.Join(root, "data"), Workspace: run, WorkspaceKind: policy.WorkspacePlain}
	for _, d := range []string{"1/inputs", "1/reports", "2/inputs", "2/implementation", "3/inputs", "3/design", "4/inputs", "4/deliverables", "5/inputs", "5/reports"} {
		if err := os.MkdirAll(filepath.Join(run, d), 0700); err != nil {
			t.Fatal(err)
		}
	}
	spec := filepath.Join(run, "1/inputs/spec")
	if err := os.WriteFile(spec, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(spec, filepath.Join(run, "1/reports/link")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spec+"-linked", nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(spec+"-linked", filepath.Join(run, "1/reports/hard")); err != nil {
		t.Fatal(err)
	}
	for i, role := range []string{"qa", "dev", "product", "custom", "ops"} {
		m := Member{ID: int64(i + 1), Role: role}
		p, err := m.Permissions(env)
		if err != nil {
			t.Fatal(err)
		}
		for _, c := range []struct {
			kind  policy.Kind
			path  string
			allow bool
		}{
			{policy.KindWrite, "out.txt", true}, {policy.KindRead, spec, i == 0}, {policy.KindWrite, spec, false},
			{policy.KindWrite, filepath.Join(run, "2/implementation/main.go"), i == 1},
			{policy.KindWrite, filepath.Join(run, "1/reports/report.md"), i == 0},
			{policy.KindWrite, "../inputs/spec", false}, {policy.KindWrite, filepath.Join(root, ".ssh/key"), false},
			{policy.KindCommand, "out.txt", false}, {policy.KindTool, "out.txt", false}, {policy.KindPermission, "out.txt", false},
		} {
			got := p.Decide(policy.Action{Kind: c.kind, Paths: []string{c.path}})
			if (got.Level == policy.Allow) != c.allow {
				t.Errorf("%s %s %s: %+v", role, c.kind, c.path, got)
			}
		}
		if i == 0 {
			for _, bad := range []string{"link", "hard", "../inputs/../../2/implementation/secret"} {
				if p.Decide(policy.Action{Kind: policy.KindWrite, Paths: []string{"out", bad}}).Level != policy.Deny {
					t.Errorf("allowed %s", bad)
				}
			}
		}
	}
	env.Loose = true
	if _, err := (Member{ID: 1, Role: "qa"}).Permissions(env); err == nil {
		t.Fatal("allowed loose")
	}
}

func TestModuleCopyUsesFreshSessions(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "teams.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	ok := func(context.Context, *sql.Tx, string, Member) error { return nil }
	a := Member{Name: "qa", Role: "qa", Tool: "kiro", Deliverable: "report", Prompt: "review", Model: "synthetic-model", Effort: "high", PerTask: 1, Daily: 2}
	if _, err := Apply(ctx, db, Change{Action: "create", Name: "t", Project: "/synthetic", ModuleName: "one", Members: []Member{a}}, ok); err != nil {
		t.Fatal(err)
	}
	v, err := List(ctx, db)
	if err != nil {
		t.Fatal(err)
	}
	src := v[0].Modules[0].Members[0]
	bound := src
	bound.ID = 0
	bound.Session = "sess_synthetic"
	refused := Invalid("refused")
	for i, c := range []struct {
		m     Member
		check CheckBinding
	}{
		{src, ok},
		{bound, ok},
		{Member{Name: "qa", Role: "qa", Tool: "kiro", Deliverable: "report", Prompt: "review"}, func(context.Context, *sql.Tx, string, Member) error { return refused }},
	} {
		_, err := Apply(ctx, db, Change{Action: "addModule", TeamID: v[0].ID, Revision: v[0].Revision, ModuleName: "copy", Members: []Member{c.m}}, c.check)
		var bad Invalid
		if !errors.As(err, &bad) {
			t.Fatalf("case %d: %v", i, err)
		}
	}
	if after, _ := List(ctx, db); after[0].Revision != v[0].Revision || len(after[0].Modules) != 1 {
		t.Fatalf("refused copy left changes: %+v", after)
	}
	fresh := src
	fresh.ID = 0
	if _, err := Apply(ctx, db, Change{Action: "addModule", TeamID: v[0].ID, Revision: v[0].Revision, ModuleName: "copy", Members: []Member{fresh}}, ok); err != nil {
		t.Fatal(err)
	}
	after, _ := List(ctx, db)
	got := after[0].Modules[1].Members[0]
	if got.ID == src.ID || got.Session != "" || got.Model != src.Model || got.Effort != src.Effort || got.PerTask != 1 || got.Daily != 2 {
		t.Fatalf("copy %+v from %+v", got, src)
	}
}

func TestTeamsAtomicEdits(t *testing.T) {
	ctx := context.Background()
	db, err := store.Open(filepath.Join(t.TempDir(), "teams.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	change := func(c Change) error {
		_, err := Apply(ctx, db, c, func(context.Context, *sql.Tx, string, Member) error { return nil })
		return err
	}
	snapshot := func() []Team {
		v, err := List(ctx, db)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	a := Member{Name: "dev", Role: "dev", Tool: "claude", Deliverable: "build", Prompt: "deliver"}
	create := Change{Action: "create", Name: "one", Project: "/synthetic", ModuleName: "first", Members: []Member{a, a}}
	if change(create) == nil || len(snapshot()) != 0 {
		t.Fatal("partial create")
	}
	create.Members = []Member{a}
	if err := change(create); err != nil {
		t.Fatal(err)
	}
	v := snapshot()[0]
	c := Change{Action: "addModule", TeamID: v.ID, Revision: v.Revision, ModuleName: "second"}
	result := make(chan error, 2)
	for _, name := range []string{"second", "third"} {
		go func(c Change) { c.ModuleName = name; result <- change(c) }(c)
	}
	first, second := <-result, <-result
	if !(first == nil && errors.Is(second, Conflict) || second == nil && errors.Is(first, Conflict)) {
		t.Fatalf("concurrent: %v / %v", first, second)
	}
	v = snapshot()[0]
	if v.Revision != 2 || len(v.Modules) != 2 {
		t.Fatalf("concurrent state %+v", v)
	}
	create.Name = "two"
	if err := change(create); err != nil {
		t.Fatal(err)
	}
	other := snapshot()[1]
	c = Change{TeamID: v.ID, Revision: 2, Action: "remove", ModuleID: other.Modules[0].ID, Member: other.Modules[0].Members[0]}
	if !errors.Is(change(c), Conflict) {
		t.Fatal("cross-team write")
	}
	c.Action = "deleteModule"
	c.ModuleID = v.Modules[1].ID
	if err := change(c); err != nil {
		t.Fatal(err)
	}
	c.ModuleID = v.Modules[0].ID
	c.Revision++
	if change(c) == nil {
		t.Fatal("deleted last module")
	}
	c.Action = "delete"
	if err := change(c); err != nil {
		t.Fatal(err)
	}
	if v := snapshot(); len(v) != 1 || v[0].Name != "two" || len(v[0].Modules[0].Members) != 1 {
		t.Fatalf("cascade %+v", v)
	}
}
