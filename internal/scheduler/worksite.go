package scheduler

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// ConfirmWorkSite asks the owner, in the chat of the phone task whose
// process tree pid is in, about a write to a work site (internal/wt,
// 工作站点). summary is the request as wt will send it; it is the
// approval card. The owner answers with the card's buttons, a reply or
// the console; no answer within wait is a no (source timeout).
//
// Unlike the executors' approvals the AI's own command (agentrelay wt)
// waits for the answer, for both executors, with the round's clocks
// stopped; and approving lets only this request through: the round grant
// neither lets it through nor comes from it (task.RuleWorkSiteWrite).
// The run's 完全权限 and the owner's per-folder permissions do not apply
// either. why is the reason for a no, for the AI.
func (s *Scheduler) ConfirmWorkSite(ctx context.Context, pid int, summary string, wait time.Duration) (ok bool, why string) {
	rs := s.runOfProcess(pid)
	if rs == nil {
		return false, "认不出是哪个任务发起的，没法发确认卡片"
	}
	db := context.WithoutCancel(ctx)
	r, err := s.store.RequestApproval(db, task.ApprovalInput{RunID: rs.id, RuleID: task.RuleWorkSiteWrite, Summary: summary,
		IgnoreGrant: true})
	switch {
	case errors.Is(err, task.ErrConflict):
		return false, "任务正在结束"
	case err != nil:
		s.logf("scheduler: work site approval for run %d: %v", rs.id, err)
		return false, "没能发出确认卡片"
	case r.Busy:
		return false, "这一轮还有一项在等主人确认，等它处理完再发"
	case r.Granted || r.OwnerRule:
		// Neither happens with IgnoreGrant and no owner rule; refuse to be safe.
		return false, "没能发出确认卡片"
	}
	s.approvalCreated(db, rs, r, policy.Decision{Level: policy.Ask, Rule: task.RuleWorkSiteWrite}, summary, waitingLine(summary))
	wctx, cancel := context.WithTimeout(ctx, wait)
	decided := s.wait(wctx, rs, r.ApprovalID)
	cancel()
	if !decided {
		if _, err := s.decide(db, task.DecideInput{ApprovalID: r.ApprovalID, Decision: task.Declined, Source: task.SourceTimeout}); err != nil {
			s.logf("scheduler: work site approval %d: %v", r.ApprovalID, err)
		}
	}
	if _, _, err := s.store.TakeReply(db, r.ApprovalID); err != nil { // a Codex run's reply flag: nobody else takes it
		s.logf("scheduler: reply of approval %d: %v", r.ApprovalID, err)
	}
	a, err := s.store.Approval(db, r.ApprovalID)
	switch {
	case err != nil:
		return false, "读不到主人的回复"
	case a.State == task.Approved:
		return true, ""
	case a.Source == task.SourceTimeout:
		return false, "主人在 " + minutes(wait) + "内没有回复，按不同意处理"
	case a.State == task.Declined:
		return false, "主人不同意"
	}
	return false, "确认已失效（任务停下了或后台重启了）"
}

// runOfProcess is the run this instance executes whose executor process
// tree pid is in.
func (s *Scheduler) runOfProcess(pid int) *runState {
	root, ok, err := s.rootOf(pid)
	if err != nil || !ok {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, rs := range s.runs {
		rs.mu.Lock()
		p := rs.pid
		rs.mu.Unlock()
		if p == root {
			return rs
		}
	}
	return nil
}

// waitingLine is the task card's 等你确认 for a work site write: the first
// two lines of its summary (the site, the method and address) in one.
func waitingLine(summary string) string {
	lines := strings.SplitN(summary, "\n", 3)
	if len(lines) > 2 {
		lines = lines[:2]
	}
	return strings.Join(lines, " · ")
}

func minutes(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%d 分钟", int(d.Round(time.Minute).Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Seconds()))
}
