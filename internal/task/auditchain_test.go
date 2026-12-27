package task

import (
	"strings"
	"testing"
	"time"
)

// 审计记录哈希链：每条链上一条；删中间一条、删最早几条（不是清理删的）或塞一条没哈希的，
// 校验都查得出来；90 天清理删的不算断，清空后接着写也接得上。
func TestAuditHashChain(t *testing.T) {
	e := newEnv(t)
	// Before the chain: a row written by an older version, no hash.
	if _, err := e.db.Exec(`INSERT INTO audit_event (id, at, event_type) VALUES (1, ?, 'task_created')`, e.clock.Now().UnixMilli()); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := e.s.AppendAudit(e.ctx, AuditEvent{Type: "action_judged", Target: "git push", Decision: "denied", RuleID: "deny.push-default"}); err != nil {
			t.Fatal(err)
		}
		e.clock.Advance(time.Hour)
	}
	c, err := e.s.VerifyAudit(e.ctx)
	if err != nil || !c.OK || c.Rows != 6 || c.Hashed != 5 || c.Since == 0 {
		t.Fatalf("%+v %v", c, err)
	}
	// 90 days on: the purge deletes them all; the next row links to the anchor.
	e.clock.Advance(AuditRetention + time.Hour)
	if n, err := e.s.PurgeAudit(e.ctx); err != nil || n != 6 {
		t.Fatal(n, err)
	}
	for i := 0; i < 3; i++ {
		e.s.AppendAudit(e.ctx, AuditEvent{Type: "follow_up", Decision: "accepted"})
		e.clock.Advance(time.Minute)
	}
	if c, _ = e.s.VerifyAudit(e.ctx); !c.OK || c.Rows != 3 {
		t.Fatalf("after purge %+v", c)
	}
	var mid int64
	e.db.QueryRow("SELECT id FROM audit_event ORDER BY id LIMIT 1 OFFSET 1").Scan(&mid)
	// Deleting a row in the middle breaks it.
	e.db.Exec("DELETE FROM audit_event WHERE id=?", mid)
	if c, _ = e.s.VerifyAudit(e.ctx); c.OK || c.Broken != mid+1 || !strings.Contains(c.Why, "中间有记录被删了") {
		t.Fatalf("middle %+v", c)
	}
	// A row slipped in without a hash.
	e2 := newEnv(t)
	e2.s.AppendAudit(e2.ctx, AuditEvent{Type: "follow_up"})
	e2.db.Exec(`INSERT INTO audit_event (at, event_type) VALUES (1, 'follow_up')`)
	if c, _ = e2.s.VerifyAudit(e2.ctx); c.OK || !strings.Contains(c.Why, "没有哈希") {
		t.Fatalf("unhashed %+v", c)
	}
	// The first rows deleted (not by the purge).
	e3 := newEnv(t)
	for i := 0; i < 3; i++ {
		e3.s.AppendAudit(e3.ctx, AuditEvent{Type: "follow_up"})
	}
	e3.db.Exec("DELETE FROM audit_event WHERE id=1")
	if c, _ = e3.s.VerifyAudit(e3.ctx); c.OK || !strings.Contains(c.Why, "最早的几条") {
		t.Fatalf("head %+v", c)
	}
	// A changed row (the trigger refuses UPDATE; a copy written over it).
	e4 := newEnv(t)
	e4.s.AppendAudit(e4.ctx, AuditEvent{Type: "action_judged", Decision: "denied"})
	var prev, hash string
	e4.db.QueryRow("SELECT prev_hash, entry_hash FROM audit_event WHERE id=1").Scan(&prev, &hash)
	e4.db.Exec("DELETE FROM audit_event WHERE id=1")
	e4.db.Exec(`INSERT INTO audit_event (id, at, event_type, decision, prev_hash, entry_hash) VALUES (1, 1, 'action_judged', 'auto_allowed', ?, ?)`, prev, hash)
	if c, _ = e4.s.VerifyAudit(e4.ctx); c.OK || !strings.Contains(c.Why, "被改过") {
		t.Fatalf("changed %+v", c)
	}
}
