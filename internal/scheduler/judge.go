package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/guard"
	"agentrelay/internal/policy"
	"agentrelay/internal/pushproxy"
	"agentrelay/internal/redact"
	"agentrelay/internal/task"
)

// Audit event and its decisions written by the judge (design「审计」);
// approval_requested and approval_decided are written by internal/task.
const (
	AuditActionJudged = "action_judged"

	JudgedAllowed       = "auto_allowed"   // 自动放行: Policy says 直接做
	JudgedDenied        = "denied"         // 拒绝: Policy says 不做
	JudgedRoundApproved = "round_approved" // 本轮已同意: 先问你 under the round grant
	JudgedBlocked       = "blocked"        // Kiro: 先问你 while another approval of the round is pending
	JudgedExecutorAuto  = "executor_auto"  // Codex ran it without an approval request (decision source)

	sourcePolicy = "policy"
	// JudgedFullAccess and sourceFullAccess: accepted under the owner's
	// 完全权限, whatever the rules say.
	JudgedFullAccess = "full_access"
	sourceFullAccess = "full_access"
	sourceGrant      = "round_grant"
)

// proxyPlan is what an approved push or PR needs: the Policy decision and
// the AI's command (only its literal PR title and body are used).
type proxyPlan struct {
	decision policy.Decision
	command  string
}

// SummaryCommand starts an approval summary that is the command itself:
// the card shows what follows as code.
const SummaryCommand = "运行命令："

// maxSummaryCommand bounds the command an approval shows.
const maxSummaryCommand = 300

// describeAction is what an approval asks about, in the owner's terms: the
// command the AI wants to run (SummaryCommand, credentials screened), or
// the files it wants to read, change or delete (home as ~). Other actions
// fall back to describe. The owner judges by it, so it is the action
// itself, not the rule's category.
func (s *Scheduler) describeAction(d policy.Decision, a policy.Action) string {
	switch a.Kind {
	case policy.KindCommand:
		if c := strings.TrimSpace(a.Command); c != "" {
			c = strings.Join(strings.Fields(redact.Screen(c)), " ")
			if r := []rune(c); len(r) > maxSummaryCommand {
				c = string(r[:maxSummaryCommand-1]) + "…"
			}
			return SummaryCommand + c
		}
	case policy.KindRead, policy.KindWrite, policy.KindDelete:
		if len(a.Paths) > 0 {
			verb := map[policy.Kind]string{policy.KindRead: "读", policy.KindWrite: "改", policy.KindDelete: "删除"}[a.Kind]
			var ps []string
			for i, p := range a.Paths {
				if i == 3 {
					ps = append(ps, fmt.Sprintf("等 %d 个文件", len(a.Paths)))
					break
				}
				if s.cfg.Home != "" && (p == s.cfg.Home || strings.HasPrefix(p, s.cfg.Home+"/")) {
					p = "~" + p[len(s.cfg.Home):]
				}
				ps = append(ps, p)
			}
			return verb + " " + strings.Join(ps, "、")
		}
	}
	return describe(d)
}

// describe is an approval's action text, redacted: the rule title and the
// target (path category or program and subcommand).
func describe(d policy.Decision) string {
	if d.Target == "" {
		return policy.RuleTitle(d.Rule)
	}
	return policy.RuleTitle(d.Rule) + "（" + d.Target + "）"
}

// judge is the run's Callbacks.Judge, for both executors; for Kiro the
// guard.sock service calls it (design「确认请求」).
//
//   - 直接做: accept. 不做: decline with the reason; the round grant never
//     changes this.
//   - 先问你 under the round grant: accept, or, for a push or PR, let
//     PushProxy do it and decline with its result.
//   - 先问你 while another approval of the round is pending: Kiro is
//     blocked and told to end the round; Codex waits for that decision and
//     is judged again.
//   - 先问你 otherwise: an approval request and its card. Kiro is blocked
//     and told to explain and end the round (Paused); Codex waits for the
//     decision, its clocks stopped.
func (s *Scheduler) judge(ctx context.Context, rs *runState, req executor.ActionRequest) executor.Judgement {
	j := s.judgeAction(ctx, rs, req)
	if j.Verdict == executor.Accept && len(req.Changes) > 0 {
		s.recordFiles(context.WithoutCancel(ctx), rs, req)
	}
	return j
}

func (s *Scheduler) judgeAction(ctx context.Context, rs *runState, req executor.ActionRequest) executor.Judgement {
	if rs.policy == nil {
		return executor.Judgement{Verdict: executor.Decline}
	}
	db := context.WithoutCancel(ctx)
	d := rs.policy.Decide(req.Action)
	if d.Proxy {
		w := rs.info.Workspace
		branch, err := s.currentBranch(db, w, w.Folder(d.Folder))
		if err != nil {
			s.logf("scheduler: push of #%d: %v", rs.info.Task.Number, err) // "" refuses it
		}
		d = rs.policy.OnBranch(d, branch)
	}
	if rs.full && !(d.Level == policy.Deny && d.Rule == policy.RuleWorkSites) {
		// 完全权限: the owner chose to run the AI like on their own
		// terminal. Everything is accepted (pushes are the AI's own); the
		// level the rules would have given is kept in the audit record.
		// Going around 工作站点 is refused all the same.
		s.auditJudged(db, rs, d, JudgedFullAccess, sourceFullAccess)
		return executor.Judgement{Verdict: executor.Accept}
	}
	switch d.Level {
	case policy.Allow:
		s.auditJudged(db, rs, d, JudgedAllowed, sourcePolicy)
		return executor.Judgement{Verdict: executor.Accept}
	case policy.Deny:
		s.auditJudged(db, rs, d, JudgedDenied, sourcePolicy)
		return executor.Judgement{Verdict: executor.Decline, Message: guard.DenyMessage(policy.RuleTitle(d.Rule))}
	}
	codex := rs.info.Task.Executor.WaitsInProcess() // Codex, Claude Code: the judge call waits for the owner
	summary := s.describeAction(d, req.Action)
	plan := proxyPlan{decision: d, command: req.Action.Command}
	if s.ownerAllows(db, rs, d) {
		// The owner allowed this for the folder (控制台「权限」): 直接做,
		// no card, the round grant untouched. A push still goes through
		// PushProxy, under an approval recorded as approved at once.
		s.auditJudged(db, rs, d, JudgedOwnerAllowed, sourceOwnerRule)
		if !d.Proxy {
			return executor.Judgement{Verdict: executor.Accept}
		}
		r, err := s.store.RequestApproval(db, task.ApprovalInput{RunID: rs.id, RuleID: d.Rule, Summary: summary,
			AuditTarget: auditSummary(d), Proxied: true, OwnerRule: true, ExecutorRequestID: req.RequestID, ExecutorItemID: req.ItemID})
		if err != nil {
			if !errors.Is(err, task.ErrConflict) {
				s.logf("scheduler: owner-rule push for run %d: %v", rs.id, err)
			}
			return executor.Judgement{Verdict: executor.Cancel}
		}
		guard.ExtendDeadline(ctx)
		return executor.Judgement{Verdict: executor.Decline, Message: s.runProxy(ctx, rs, r.ApprovalID, plan)}
	}
	for {
		r, err := s.store.RequestApproval(db, task.ApprovalInput{RunID: rs.id, RuleID: d.Rule, Summary: summary,
			AuditTarget: auditSummary(d), Proxied: d.Proxy, ExecutorRequestID: req.RequestID, ExecutorItemID: req.ItemID,
			IgnoreGrant: s.noRoundGrant.Load()})
		if err != nil {
			if !errors.Is(err, task.ErrConflict) {
				s.logf("scheduler: approval for run %d: %v", rs.id, err)
			}
			return executor.Judgement{Verdict: executor.Cancel} // the run is ending or being stopped
		}
		switch {
		case r.Granted:
			s.auditJudged(db, rs, d, JudgedRoundApproved, sourceGrant)
			if d.Proxy {
				guard.ExtendDeadline(ctx)
				return executor.Judgement{Verdict: executor.Decline, Message: s.runProxy(ctx, rs, r.ApprovalID, plan)}
			}
			return executor.Judgement{Verdict: executor.Accept}
		case r.Busy:
			if !codex {
				s.auditJudged(db, rs, d, JudgedBlocked, sourcePolicy)
				return executor.Judgement{Verdict: executor.Decline, Paused: true, Message: guard.PendingMessage}
			}
			if !s.wait(ctx, rs, r.ApprovalID) {
				return executor.Judgement{Verdict: executor.Cancel}
			}
			continue
		}
		if d.Proxy && !codex { // the Kiro continuation performs it
			s.mu.Lock()
			s.plans[r.ApprovalID] = plan
			s.mu.Unlock()
		}
		s.approvalCreated(db, rs, r, d, summary, summary)
		if !codex {
			return executor.Judgement{Verdict: executor.Decline, Paused: true, Message: guard.AskMessage(summary)}
		}
		if !s.wait(ctx, rs, r.ApprovalID) {
			return executor.Judgement{Verdict: executor.Cancel}
		}
		if _, _, err := s.store.TakeReply(db, r.ApprovalID); err != nil {
			s.logf("scheduler: reply of approval %d: %v", r.ApprovalID, err)
		}
		a, err := s.store.Approval(db, r.ApprovalID)
		switch {
		case err != nil:
			return executor.Judgement{Verdict: executor.Cancel}
		case a.State == task.Approved && d.Proxy:
			return executor.Judgement{Verdict: executor.Decline, Message: s.runProxy(ctx, rs, r.ApprovalID, plan)}
		case a.State == task.Approved:
			return executor.Judgement{Verdict: executor.Accept}
		case a.State == task.Declined || a.Source == task.SourceTimeout:
			return executor.Judgement{Verdict: executor.Decline, Message: kiro.DeclinedPrompt(summary)}
		}
		return executor.Judgement{Verdict: executor.Cancel} // expired by a stop or restart
	}
}

// wait holds a Codex judge until the approval is decided; false when the
// run's context ends first. The round's clocks stop while any judge of
// the run is held (task.EnterApprovalWait).
func (s *Scheduler) wait(ctx context.Context, rs *runState, approvalID int64) bool {
	s.hold(rs, +1)
	defer s.hold(rs, -1)
	db := context.WithoutCancel(ctx)
	for {
		ch := s.waiter(approvalID)
		a, err := s.store.Approval(db, approvalID)
		if err == nil && a.State != "pending" {
			s.lockApprovals(a.RoundID)() // the decision's follow-up (decide) is done
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-ch:
		case <-time.After(s.poll):
		}
	}
}

func (s *Scheduler) hold(rs *runState, delta int) {
	rs.mu.Lock()
	before := rs.blocked
	rs.blocked += delta
	after := rs.blocked
	rs.mu.Unlock()
	var err error
	switch {
	case before == 0 && after > 0:
		err = s.store.EnterApprovalWait(context.Background(), rs.id)
	case before > 0 && after == 0:
		err = s.store.LeaveApprovalWait(context.Background(), rs.id)
	}
	if err != nil && !errors.Is(err, task.ErrConflict) {
		s.logf("scheduler: approval wait of run %d: %v", rs.id, err)
	}
}

func (s *Scheduler) waiter(approvalID int64) chan struct{} {
	s.mu.Lock()
	defer s.mu.Unlock()
	ch := s.waiters[approvalID]
	if ch == nil {
		ch = make(chan struct{})
		s.waiters[approvalID] = ch
	}
	return ch
}

// signal wakes the judges waiting for approvalID.
func (s *Scheduler) signal(approvalID int64) {
	s.mu.Lock()
	ch := s.waiters[approvalID]
	delete(s.waiters, approvalID)
	s.mu.Unlock()
	if ch != nil {
		close(ch)
	}
}

// approvalCreated registers and announces a new approval request: the
// approval card (a new message) and 等你确认 on the task card, which says
// waiting.
func (s *Scheduler) approvalCreated(ctx context.Context, rs *runState, r task.Requested, d policy.Decision, summary, waiting string) {
	defer s.lockApprovals(rs.info.RoundID)()
	t := rs.info.Task
	card, err := s.store.RegisterCard(ctx, task.CardInput{Kind: task.CardApproval, TaskID: t.ID, ApprovalID: r.ApprovalID,
		Channel: string(rs.chat.Channel), ChatID: rs.chat.ChatID})
	if err != nil {
		s.logf("scheduler: approval card %d: %v", r.ApprovalID, err)
	}
	var push *PushPlan
	if d.Proxy {
		remote := d.Remote
		if remote == "" {
			remote = "origin"
		}
		w := rs.info.Workspace
		f := w.Folder(d.Folder)
		branch, err := s.currentBranch(ctx, w, f)
		if err != nil {
			s.logf("scheduler: approval %d: %v", r.ApprovalID, err)
		}
		push = &PushPlan{Remote: remote, Branch: branch, PR: d.ProxyKind == policy.ProxyPR, Base: f.DefaultBranch}
	}
	s.notify(ctx, ApprovalCard{Chat: rs.chat, CardID: card, ApprovalID: r.ApprovalID, TaskID: t.ID, Number: t.Number,
		State: "pending", Summary: summary, RuleID: d.Rule, Push: push,
		ReplyTo: s.round(rs.info.RoundID).replyTo, RoundID: rs.info.RoundID, NoRoundGrant: s.noRoundGrant.Load()})
	s.editRound(rs.info.RoundID, func(m *roundMem) { m.waiting = waiting })
	s.runningCard(ctx, rs)
}

// decide applies a decision (button, reply, console, timeout) and, when it
// is the one that applied, follows it up (decided). Both happen under the
// round's approval lock: the decision's card updates come after the
// approval's announcement, and a Codex judge that sees the decision waits
// for them before the round goes on (wait).
func (s *Scheduler) decide(ctx context.Context, in task.DecideInput) (task.Decided, error) {
	a, err := s.store.Approval(ctx, in.ApprovalID)
	if err != nil {
		return task.Decided{}, err
	}
	defer s.lockApprovals(a.RoundID)()
	d, err := s.store.Decide(ctx, in)
	if err == nil && d.Applied {
		s.decided(ctx, in.ApprovalID, d)
	}
	return d, err
}

// decided follows an applied decision: it wakes a waiting Codex judge,
// updates the approval card and the task card, and starts the Kiro
// continuation when the decision inserted one. The caller (decide) holds
// the round's approval lock.
func (s *Scheduler) decided(ctx context.Context, approvalID int64, d task.Decided) {
	a, err := s.store.Approval(ctx, approvalID)
	if err != nil {
		s.logf("scheduler: approval %d: %v", approvalID, err)
		s.signal(approvalID)
		return
	}
	s.mu.Lock()
	rs := s.runs[a.RunID]
	s.mu.Unlock()
	live := rs != nil && rs.isClaimed()
	if a.State == task.Approved && (live || d.ContinueRunID != 0) {
		// Before a waiting Codex judge wakes up: the rest of the round,
		// its end included, must find the new card.
		s.moveCard(ctx, a)
	}
	s.signal(approvalID)
	s.approvalCard(ctx, a)
	s.editRound(a.RoundID, func(m *roundMem) { m.waiting = "" })
	if live {
		s.runningCard(ctx, rs)
	}
	s.startRun(d.ContinueRunID)
}

// moveCard gives the round of an approved action a new task card under the
// approval card (lark-bridge-alignment R1.4): the old task card collapses
// to 「等你确认｜…」 pointing down, and the round's steps and result go on
// in the new one, which shows the round as running right away.
func (s *Scheduler) moveCard(ctx context.Context, a task.ApprovalInfo) {
	old := s.cardOf(ctx, a.RoundID)
	if old == 0 || a.CardID == 0 {
		return
	}
	t, err := s.store.Task(ctx, a.TaskID)
	if err != nil {
		s.logf("scheduler: task %d: %v", a.TaskID, err)
		return
	}
	chat, err := s.chat(ctx, t.BindingID)
	if err != nil {
		s.logf("%v", err)
		return
	}
	r, err := s.store.Round(ctx, a.RoundID)
	if err != nil {
		s.logf("scheduler: round %d: %v", a.RoundID, err)
		return
	}
	card, err := s.store.MoveRoundCard(ctx, a.RoundID, old, task.CardInput{Kind: task.CardTask, TaskID: t.ID,
		Channel: string(chat.Channel), ChatID: chat.ChatID})
	if err != nil {
		s.logf("scheduler: new task card of #%d after approval %d: %v", t.Number, a.ID, err)
		return
	}
	if card == old {
		return
	}
	m := s.editRound(a.RoundID, func(m *roundMem) { m.cardID = card })
	base := TaskCard{Chat: chat, TaskID: t.ID, Number: t.Number, RoundID: a.RoundID, Executor: t.Executor, Kind: t.Kind,
		State: CardRunning, FollowUp: r.Kind == "follow_up", Steps: m.steps, StepCount: m.stepsN, Kept: true, Notes: m.notes,
		Elapsed: elapsed(r, s.now()), Model: m.model, Effort: m.effort}
	moved := base
	moved.CardID, moved.Moved = old, true
	s.notify(ctx, moved)
	next := base
	next.CardID, next.From, next.Under, next.ReplyTo, next.Stop = card, old, a.CardID, m.replyTo, true
	s.notify(ctx, next)
}

func (s *Scheduler) approvalCard(ctx context.Context, a task.ApprovalInfo) {
	t, err := s.store.Task(ctx, a.TaskID)
	if err != nil {
		return
	}
	chat, err := s.chat(ctx, t.BindingID)
	if err != nil {
		return
	}
	s.notify(ctx, ApprovalCard{Chat: chat, CardID: a.CardID, ApprovalID: a.ID, TaskID: a.TaskID, Number: a.Number,
		State: a.State, Source: a.Source, DecidedAt: a.DecidedAt, Summary: a.Summary, RuleID: a.RuleID, ExpiresAt: a.ExpiresAt,
		Via: a.Via})
}

// continuePrompt is the prompt of a Kiro continuation (design「确认后的继
// 续」): approved, approved and pushed by PushProxy, or not approved.
func (s *Scheduler) continuePrompt(ctx context.Context, rs *runState) string {
	s.mu.Lock()
	plan, ok := s.plans[rs.info.ApprovalID]
	delete(s.plans, rs.info.ApprovalID)
	s.mu.Unlock()
	a, err := s.store.Approval(context.WithoutCancel(ctx), rs.info.ApprovalID)
	if err != nil {
		s.logf("scheduler: approval of run %d: %v", rs.id, err)
		return kiro.DeclinedPrompt("")
	}
	if a.State != task.Approved {
		return kiro.DeclinedPrompt(a.Summary)
	}
	if !a.Proxied {
		return kiro.ApprovedPrompt(a.Summary)
	}
	if !ok {
		// The plan lives in memory: after a restart it is gone (the
		// approval kept waiting, task.Recover). The round is approved now,
		// so the same push run again goes to PushProxy without asking.
		return kiro.ApprovedPrompt(a.Summary) + "后台中途重启过，这一步还没有做：现在再执行一次同样的命令，AgentRelay 会直接代为执行，不会再问。"
	}
	result, done := s.proxy(ctx, rs, a.ID, plan)
	if !done {
		result = "没有推送：" + result
	}
	return kiro.ApprovedProxyPrompt(a.Summary, result)
}

// runProxy is the judgement message of a push or PR AgentRelay performs
// for the AI (whose own command never runs).
func (s *Scheduler) runProxy(ctx context.Context, rs *runState, approvalID int64, plan proxyPlan) string {
	msg, done := s.proxy(ctx, rs, approvalID, plan)
	if !done {
		return "这一步没有执行：" + msg + "。不要换写法绕过，继续其余工作，并在结果里说明。"
	}
	return guard.ProxyMessage(msg)
}

// proxy runs the approved push or PR through PushProxy. done is true when
// it ran, msg then being its redacted result (success or failure);
// otherwise msg says why nothing ran.
func (s *Scheduler) proxy(ctx context.Context, rs *runState, approvalID int64, plan proxyPlan) (msg string, done bool) {
	f := rs.info.Workspace.Folder(plan.decision.Folder)
	if s.cfg.PushProxy == nil || f.Kind != task.KindGit {
		return "AgentRelay 的代为推送没有启用", false
	}
	conclusion := s.editRound(rs.info.RoundID, func(*roundMem) {}).reply
	res, err := s.cfg.PushProxy.Run(ctx, pushproxy.Request{
		ApprovalID: approvalID, Kind: plan.decision.ProxyKind, Remote: plan.decision.Remote,
		Repo: s.repo(f), Number: rs.info.Task.Number,
		DefaultBranch: f.DefaultBranch, Command: plan.command, Conclusion: conclusion,
		PATH: f.LoginPath,
	})
	switch {
	case errors.Is(err, pushproxy.ErrNotGranted):
		return "这一轮的同意已经失效，需要时重新申请", false
	case err != nil && res.Message == "":
		s.logf("scheduler: push of #%d: %v", rs.info.Task.Number, err)
		return "AgentRelay 出错了", false
	case err != nil:
		s.logf("scheduler: push of #%d recorded late: %v", rs.info.Task.Number, err)
	}
	return res.Message, true
}

// auditJudged appends action_judged for an action that did not create an
// approval request (approval_requested covers those).
func (s *Scheduler) auditJudged(ctx context.Context, rs *runState, d policy.Decision, decision, source string) {
	t := rs.info.Task
	err := s.store.AppendAudit(ctx, task.AuditEvent{Type: AuditActionJudged, Channel: t.Channel, BindingID: t.BindingID,
		TaskNumber: t.Number, RoundID: rs.info.RoundID, RunID: rs.id, Level: d.Level.String(), RuleID: d.Rule,
		Target: auditTarget(d.Target), Decision: decision, DecisionSource: source})
	if err != nil {
		s.logf("scheduler: audit of run %d: %v", rs.id, err)
	}
}

// Unjudged is codexapp.Executor.Unjudged: an action Codex ran without an
// approval request is graded after the fact and audited with decision
// source executor_auto. It does not block the protocol reader.
func (s *Scheduler) Unjudged(req executor.Request, a executor.ActionRequest) {
	s.mu.Lock()
	rs := s.runs[req.Run]
	s.mu.Unlock()
	if rs == nil || rs.policy == nil {
		return
	}
	d := rs.policy.Decide(a.Action)
	go s.auditJudged(context.Background(), rs, d, d.Level.String(), JudgedExecutorAuto)
}
