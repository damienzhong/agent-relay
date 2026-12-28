package scheduler

import (
	"context"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/modelroute"
	"agentrelay/internal/task"
)

// CustomRouter is what 按任务自动选 needs of the custom model executor
// (custom.Executor): a tool-less question to the helper model, and the
// model of each tier.
type CustomRouter interface {
	Pick(ctx context.Context, prompt string) (answer string, fallback bool, err error)
	TierModel(tier string) string
}

// NoteHelperFallback: the helper model could not be used, the default
// model judged the tier (design: 所选模型不可用，已改用默认模型).
const NoteHelperFallback = "helper_fallback"

// customTiers map the classifier's tiers to 快速、均衡、极致.
var customTiers = map[modelroute.Tier]string{modelroute.Haiku: "fast", modelroute.Sonnet: "balanced", modelroute.Opus: "max"}

var customTierWords = map[modelroute.Tier]string{modelroute.Haiku: "快速档", modelroute.Sonnet: "均衡档", modelroute.Opus: "极致档"}

// customFailed is the route reason when the choice did not answer: the
// round runs 极致 (design: 判断不出来时用极致档).
const customFailed = "没判断出来，用极致档"

// routeCustom is 按任务自动选 for a task on custom models (design 第 3 版):
// a continuation or replay runs as the round did; /opus, /sonnet, /haiku
// name 极致、均衡、快速; otherwise the helper model judges the tier and
// the effort with the same rules as Kiro's; a task's tier only goes up.
// A task on one named model keeps it; only 「强度 …」 in the message
// changes its effort.
func (s *Scheduler) routeCustom(ctx context.Context, rs *runState, ex executor.Executor, req *executor.Request) {
	info := rs.info
	if info.Task.ModelRef != custommodel.Auto {
		if rs.dir.effort != "" {
			req.Effort = rs.dir.effort
			rs.effort = req.Effort
		}
		return
	}
	db := context.WithoutCancel(ctx)
	if info.Kind == task.RunKindApprovalContinue || info.Kind == task.RunKindReplay {
		if r, ok, err := s.store.RoundRoute(db, info.RoundID); err == nil && ok {
			req.Model, req.Effort = r.Model, r.Effort
			rs.model, rs.effort, rs.routeReason, rs.routeTier = r.Model, r.Effort, r.Reason, r.Tier
		}
		return
	}
	cr, ok := ex.(CustomRouter)
	if !ok {
		return
	}
	var r modelroute.Route
	if rs.dir.tier != "" {
		r = modelroute.Route{Tier: modelroute.ParseTier(rs.dir.tier), Reason: modelroute.OwnerReason}
	} else {
		title := ""
		if st, ok := s.cfg.Sessions.(SessionTitles); ok && req.SessionID != "" {
			title = st.SessionTitle(db, info.Task.Executor, req.SessionID)
		}
		ans, fallback, err := cr.Pick(ctx, modelroute.Prompt(rs.msg, info.RoundKind == "follow_up" || title != "", info.Attachments != "", title))
		if fallback {
			s.editRound(info.RoundID, func(m *roundMem) { m.notes = addNote(m.notes, NoteHelperFallback) })
		}
		if err == nil {
			r, err = modelroute.Parse(ans)
		}
		if err != nil {
			s.logf("scheduler: model choice of #%d: %v", info.Task.Number, err)
			r = modelroute.Route{Tier: modelroute.Opus, Effort: "high", Reason: customFailed}
		}
	}
	before := modelroute.None
	if prev, err := s.store.TaskTier(db, info.Task.ID); err == nil {
		before = modelroute.ParseTier(prev)
	}
	got := modelroute.Raise(r, before, "")
	switch {
	case r.Reason == customFailed:
	case rs.dir.tier != "" && got.Tier == r.Tier:
		got.Reason = "你指定的" + customTierWords[got.Tier]
	case before == modelroute.None:
		got.Reason = "自动选的" + customTierWords[got.Tier]
	case got.Tier > before:
		got.Reason = "升到" + customTierWords[got.Tier]
	default:
		got.Reason = ""
	}
	if rs.dir.effort != "" {
		got.Effort = rs.dir.effort
	}
	req.Model = cr.TierModel(customTiers[got.Tier])
	req.Effort = got.Effort
	rs.model, rs.effort, rs.routeReason, rs.routeTier = req.Model, req.Effort, got.Reason, got.Tier.String()
}
