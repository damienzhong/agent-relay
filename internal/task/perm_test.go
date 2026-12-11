package task

import (
	"errors"
	"testing"
)

func TestOwnerPerms(t *testing.T) {
	e := newEnv(t)
	// Root 1 is the Kiro folder /synthetic/repo, root 4 the Codex one.
	changed, err := e.s.SetOwnerPerm(e.ctx, 1, PermPush, true, "repo · 推送当前分支、开 PR")
	if err != nil || !changed {
		t.Fatalf("set push: %v %v", changed, err)
	}
	if changed, err := e.s.SetOwnerPerm(e.ctx, 1, PermPush, true, "repo · 推送当前分支、开 PR"); err != nil || changed {
		t.Fatalf("same value again: %v %v", changed, err)
	}
	p, err := e.s.OwnerPerms(e.ctx, 1)
	if err != nil || !p[PermPush] || len(p) != 1 {
		t.Fatalf("perms of root 1: %v %v", p, err)
	}
	if p, _ := e.s.OwnerPerms(e.ctx, 4); len(p) != 0 {
		t.Fatalf("the Codex folder of the same path got %v", p)
	}
	if _, err := e.s.SetOwnerPerm(e.ctx, 1, PermPush, false, "repo · 推送当前分支、开 PR"); err != nil {
		t.Fatal(err)
	}
	if p, _ := e.s.OwnerPerms(e.ctx, 1); len(p) != 0 {
		t.Fatalf("after turning off: %v", p)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='setting_changed' AND rule_id='perm.push'`); n != 2 {
		t.Fatalf("setting_changed audits=%d", n)
	}
	if s := e.str(t, `SELECT group_concat(decision, ',') FROM (SELECT decision FROM audit_event WHERE event_type='setting_changed' ORDER BY id)`); s != "allow,ask" {
		t.Fatalf("audit decisions %s", s)
	}
	if _, err := e.s.SetOwnerPerm(e.ctx, 1, "deploy", true, "x"); err == nil {
		t.Fatal("unknown permission accepted")
	}
	e.exec(t, `UPDATE workspace_root SET removed_at=1 WHERE id=2`)
	if _, err := e.s.SetOwnerPerm(e.ctx, 2, PermDependency, true, "x"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("removed folder: %v", err)
	}
	if _, err := e.s.SetOwnerPerm(e.ctx, 3, PermDiscard, true, "repo2 · 切换分支"); err != nil {
		t.Fatal(err)
	}
	all, err := e.s.AllOwnerPerms(e.ctx)
	if err != nil || len(all) != 1 || !all[3][PermDiscard] {
		t.Fatalf("all perms %v %v", all, err)
	}
}
