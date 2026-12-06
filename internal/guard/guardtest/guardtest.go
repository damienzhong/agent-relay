// Package guardtest is a small in-memory judge for tests of the guard and
// the Kiro executor. It follows design「Kiro 执行器」for one round: Policy
// grades the action; "不做" is declined; "先问你" creates the round's only
// approval request (or finds one pending) and pauses, or runs at once when
// the round is approved, with pushes and PRs handed to a fake PushProxy.
// The real judge, with the database, cards and audit, is the scheduler's
// (task 11).
package guardtest

import (
	"context"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/policy"
)

// Call is one judged action.
type Call struct {
	Request  executor.ActionRequest
	Decision policy.Decision
	Verdict  executor.Judgement
}

// Judge is the round's judge. Policy is required.
type Judge struct {
	Policy *policy.Policy
	// Proxy performs an approved push or PR and returns the redacted
	// result. Nil returns "已推送".
	Proxy func(ctx context.Context, d policy.Decision) string

	mu      sync.Mutex
	pending *policy.Decision
	asked   []policy.Decision
	granted bool
	calls   []Call
	proxied []policy.Decision
}

// Judge is executor.Callbacks.Judge.
func (j *Judge) Judge(ctx context.Context, req executor.ActionRequest) executor.Judgement {
	d := j.Policy.Decide(req.Action)
	v := j.decide(ctx, d)
	j.mu.Lock()
	j.calls = append(j.calls, Call{Request: req, Decision: d, Verdict: v})
	j.mu.Unlock()
	return v
}

func (j *Judge) decide(ctx context.Context, d policy.Decision) executor.Judgement {
	switch d.Level {
	case policy.Allow:
		return executor.Judgement{Verdict: executor.Accept}
	case policy.Deny:
		return executor.Judgement{Verdict: executor.Decline, Message: guard.DenyMessage(policy.RuleTitle(d.Rule))}
	}
	j.mu.Lock()
	granted, pending := j.granted, j.pending != nil
	if !granted && !pending {
		dd := d
		j.pending = &dd
		j.asked = append(j.asked, d)
	}
	j.mu.Unlock()
	switch {
	case granted && d.Proxy:
		guard.ExtendDeadline(ctx)
		result := "已推送"
		if j.Proxy != nil {
			result = j.Proxy(ctx, d)
		}
		j.mu.Lock()
		j.proxied = append(j.proxied, d)
		j.mu.Unlock()
		return executor.Judgement{Verdict: executor.Decline, Message: guard.ProxyMessage(result)}
	case granted:
		return executor.Judgement{Verdict: executor.Accept}
	case pending:
		return executor.Judgement{Verdict: executor.Decline, Paused: true, Message: guard.PendingMessage}
	default:
		return executor.Judgement{Verdict: executor.Decline, Paused: true, Message: guard.AskMessage(Describe(d))}
	}
}

// Describe is the action text of an approval card: the rule title and the
// redacted target.
func Describe(d policy.Decision) string {
	if d.Target == "" {
		return policy.RuleTitle(d.Rule)
	}
	return policy.RuleTitle(d.Rule) + "（" + d.Target + "）"
}

// Pending returns the pending approval request, if any.
func (j *Judge) Pending() (policy.Decision, bool) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pending == nil {
		return policy.Decision{}, false
	}
	return *j.pending, true
}

// Approve decides the pending request: approve grants the round (later "先
// 问你" actions run at once), otherwise only that action is skipped. It
// reports whether a request was pending.
func (j *Judge) Approve(approve bool) bool {
	j.mu.Lock()
	defer j.mu.Unlock()
	if j.pending == nil {
		return false
	}
	j.pending = nil
	if approve {
		j.granted = true
	}
	return true
}

// Calls returns every judged action in order.
func (j *Judge) Calls() []Call {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]Call(nil), j.calls...)
}

// Asked returns the decisions that created an approval request.
func (j *Judge) Asked() []policy.Decision {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]policy.Decision(nil), j.asked...)
}

// Proxied returns the decisions handed to the fake PushProxy.
func (j *Judge) Proxied() []policy.Decision {
	j.mu.Lock()
	defer j.mu.Unlock()
	return append([]policy.Decision(nil), j.proxied...)
}
