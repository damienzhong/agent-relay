package task

import (
	"errors"
	"testing"
	"time"
)

// A decision made in the console is a button decision via console: it
// applies once, writes via, and audits decision_source console.
func TestConsoleDecision(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	id := e.askNew(t, in.RunID)
	d, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton, Via: ViaConsole, DedupKey: "console:1"})
	if err != nil || !d.Applied || d.State != Approved {
		t.Fatalf("console decision %+v %v", d, err)
	}
	a, err := e.s.Approval(e.ctx, id)
	if err != nil || a.Via != ViaConsole || a.Source != SourceButton {
		t.Fatalf("approval %+v %v", a, err)
	}
	if n := e.count(t, `SELECT COUNT(*) FROM audit_event WHERE event_type='approval_decided' AND decision_source='console'`); n != 1 {
		t.Fatalf("console audits=%d", n)
	}
	// The chat's later button loses.
	d, err = e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Declined, Source: SourceButton})
	if err != nil || d.Applied || d.State != Approved {
		t.Fatalf("second decision %+v %v", d, err)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Expired, Source: SourceTimeout, Via: ViaConsole}); err == nil {
		t.Fatal("console may only approve or decline")
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: id, Decision: Approved, Source: SourceButton, Via: ViaOwnerRule}); err == nil {
		t.Fatal("owner_rule is not a decision")
	}
}

// An owner-rule approval is approved at once, leaves the round running
// without a grant, and lets PushProxy start.
func TestOwnerRuleApproval(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Kiro)
	r, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID, RuleID: "ask.push", Summary: "git push", Proxied: true, OwnerRule: true})
	if err != nil || !r.OwnerRule || r.Granted || r.Busy || r.ApprovalID == 0 {
		t.Fatalf("owner rule request %+v %v", r, err)
	}
	if s := e.roundState(t, in.RoundID); s != RoundRunning {
		t.Fatalf("round %s", s)
	}
	if g, _ := e.s.RoundGrant(e.ctx, in.RunID); g != 0 {
		t.Fatalf("owner rule wrote a round grant %d", g)
	}
	a, err := e.s.Approval(e.ctx, r.ApprovalID)
	if err != nil || a.State != Approved || a.Via != ViaOwnerRule {
		t.Fatalf("approval %+v %v", a, err)
	}
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: r.ApprovalID, Kind: ProxyPush, Remote: "origin", Branch: "feature"}); err != nil {
		t.Fatalf("proxy under owner rule: %v", err)
	}
	// The next ask in the round still asks: nothing was granted.
	if next := e.ask(t, in.RunID); next.Granted || next.Busy || next.ApprovalID == 0 {
		t.Fatalf("ask after owner rule %+v", next)
	}
}

// With the round grant off, a later ask in an approved round asks again,
// and its approval becomes the grant PushProxy runs under.
func TestIgnoreGrant(t *testing.T) {
	e := newEnv(t)
	in := e.running(t, Codex)
	first := e.askNew(t, in.RunID)
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: first, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	r, err := e.s.RequestApproval(e.ctx, ApprovalInput{RunID: in.RunID, RuleID: "ask.push", Proxied: true, IgnoreGrant: true})
	if err != nil || r.Granted || r.ApprovalID == first {
		t.Fatalf("ask with the grant ignored %+v %v", r, err)
	}
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: r.ApprovalID, Kind: ProxyPush, Remote: "origin", Branch: "f"}); !errors.Is(err, ErrConflict) {
		t.Fatalf("proxy before the second approval: %v", err)
	}
	if _, err := e.s.Decide(e.ctx, DecideInput{ApprovalID: r.ApprovalID, Decision: Approved, Source: SourceButton}); err != nil {
		t.Fatal(err)
	}
	if g, _ := e.s.RoundGrant(e.ctx, in.RunID); g != r.ApprovalID {
		t.Fatalf("grant %d want %d", g, r.ApprovalID)
	}
	if _, err := e.s.StartProxy(e.ctx, ProxyInput{ApprovalID: r.ApprovalID, Kind: ProxyPush, Remote: "origin", Branch: "f"}); err != nil {
		t.Fatalf("proxy after the second approval: %v", err)
	}
}

func TestSetApprovalTTL(t *testing.T) {
	e := newEnv(t)
	e.s.SetApprovalTTL(10 * time.Minute)
	in := e.running(t, Codex)
	r := e.ask(t, in.RunID)
	if want := e.clock.Now().Add(10 * time.Minute); !r.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at=%v want %v", r.ExpiresAt, want)
	}
	e.s.SetApprovalTTL(0)
	other := e.running(t, Codex)
	r = e.ask(t, other.RunID)
	if want := e.clock.Now().Add(ApprovalTTL); !r.ExpiresAt.Equal(want) {
		t.Fatalf("expires_at=%v want %v", r.ExpiresAt, want)
	}
}
