package scheduler

import (
	"context"
	"slices"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/modelroute"
	"agentrelay/internal/task"
)

// Asker is the Kiro executor's tool-less turn and model list, for the run
// req is about to start (kiro.Executor.Ask, ListModels with the run's
// kiro-cli); the automatic model choice needs both.
type Asker interface {
	Ask(ctx context.Context, req executor.Request, prompt, model, effort string) (kiro.Answer, error)
	ListModels(ctx context.Context, req executor.Request) ([]string, string, error)
}

// modelsTTL is how long the account's model list is reused.
const modelsTTL = time.Hour

type modelCache struct {
	mu  sync.Mutex
	ids []string
	def string // the account's default model (--list-models default_model)
	at  time.Time
}

// bestAllowed picks a model of tier t from models, allow-set applied;
// when the set has none of that tier it steps down (cheaper) then up, so
// the result is always within the set as long as it has any model.
func (s *Scheduler) bestAllowed(models []string, t modelroute.Tier) string {
	in := s.withinAllowed(models)
	order := []modelroute.Tier{t}
	for d := modelroute.Tier(1); d < modelroute.Opus; d++ {
		if t-d >= modelroute.Haiku {
			order = append(order, t-d)
		}
		if t+d <= modelroute.Opus {
			order = append(order, t+d)
		}
	}
	for _, tt := range order {
		if m := modelroute.Model(in, tt); m != "" {
			return m
		}
	}
	return ""
}

// allowed reports whether model is within the owner's allowed set (no
// set, or AutoModel off, means any model is allowed).
func (s *Scheduler) allowed(model string) bool {
	o := s.options()
	if !o.AutoModel || len(o.AllowedModels) == 0 || model == "" {
		return true
	}
	for _, m := range o.AllowedModels {
		if m == model {
			return true
		}
	}
	return false
}

// withinAllowed keeps only the models in the owner's allowed set; it
// returns ids unchanged when there is no set, AutoModel is off, or the
// set would leave nothing (so a task still has models to pick from).
func (s *Scheduler) withinAllowed(ids []string) []string {
	o := s.options()
	if !o.AutoModel || len(o.AllowedModels) == 0 {
		return ids
	}
	var out []string
	for _, id := range ids {
		for _, m := range o.AllowedModels {
			if m == id {
				out = append(out, id)
				break
			}
		}
	}
	if len(out) == 0 {
		return ids
	}
	return out
}

func (s *Scheduler) models(ctx context.Context, a Asker, req executor.Request) []string {
	c := &s.modelList
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.at.IsZero() || time.Since(c.at) >= modelsTTL {
		ids, def, err := a.ListModels(ctx, req)
		if err != nil {
			s.logf("scheduler: model list: %v", err)
			if c.ids == nil {
				return nil // asked again next round
			}
		} else {
			c.ids, c.def = ids, def
		}
		c.at = time.Now()
	}
	return c.ids
}

// defaultModel is the model kiro-cli runs when no --model is given, for
// the cards (「默认模型」 told the owner nothing); "" when it cannot be told.
func (s *Scheduler) defaultModel(ctx context.Context, a Asker, req executor.Request) string {
	s.models(ctx, a, req)
	c := &s.modelList
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.def
}

// route picks the model of a Kiro run (R11): a continuation or a replay
// runs as the round's last run did; /opus, /sonnet, /haiku name the tier;
// a task that took over an IDE session runs with the session's model and
// effort, as the IDE would; with 自动选模型 on, a tool-less turn picks it;
// a task's tier only goes up; a tier the account lacks runs the default
// model with the chosen effort. Without any of these the executor's
// setting stays.
func (s *Scheduler) route(ctx context.Context, rs *runState, ex executor.Executor, req *executor.Request) {
	info := rs.info
	if info.Task.Executor != task.Kiro {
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
	if rs.dir.tier == "" && s.ideSettings(db, rs, ex, req) {
		return
	}
	var r modelroute.Route
	a, canAsk := ex.(Asker)
	switch {
	case rs.dir.tier != "":
		r = modelroute.Route{Tier: modelroute.ParseTier(rs.dir.tier), Effort: req.Effort, Reason: modelroute.OwnerReason}
	case s.options().AutoModel && canAsk:
		models := s.withinAllowed(s.models(db, a, *req))
		title := ""
		if st, ok := s.cfg.Sessions.(SessionTitles); ok && req.SessionID != "" {
			title = st.SessionTitle(db, info.Task.Executor, req.SessionID)
		}
		ans, err := a.Ask(ctx, *req, modelroute.Prompt(rs.msg, info.RoundKind == "follow_up" || title != "", info.Attachments != "", title),
			modelroute.Model(models, modelroute.Haiku), "low")
		rs.routeCredits += ans.Credits // after the judgment of a big job (triage)
		if err == nil {
			r, err = modelroute.Parse(ans.Text)
		}
		if err != nil {
			s.logf("scheduler: model choice of #%d: %v", info.Task.Number, err)
			r = modelroute.Route{Tier: modelroute.Opus, Effort: "high", Reason: modelroute.FailedReason}
		}
	default:
		if rs.dir.effort != "" {
			req.Effort = rs.dir.effort
			rs.effort = req.Effort
		}
		return
	}
	if prev, err := s.store.TaskTier(db, info.Task.ID); err == nil {
		before := modelroute.ParseTier(prev)
		r = modelroute.Raise(r, before, "")
		if rs.dir.tier == "" && r.Reason != modelroute.FailedReason { // an automatic choice: fixed words, not the classifier's
			r.Reason = modelroute.Note(before, r.Tier)
		}
	} else if rs.dir.tier == "" && r.Reason != modelroute.FailedReason {
		r.Reason = modelroute.Note(modelroute.None, r.Tier)
	}
	if rs.dir.effort != "" { // 「强度 xhigh」 in the message
		r.Effort = rs.dir.effort
	}
	if canAsk {
		if m := s.bestAllowed(s.models(db, a, *req), r.Tier); m != "" {
			req.Model = m
		} else if m := modelroute.Model(s.models(db, a, *req), r.Tier); m != "" {
			req.Model = m
		}
	}
	if r.Effort != "" {
		req.Effort = r.Effort
	}
	rs.model, rs.effort, rs.routeReason, rs.routeTier = req.Model, req.Effort, r.Reason, r.Tier.String()
}

// IDEReason is the route reason of a run that took an IDE session's model
// and effort.
const IDEReason = "跟 IDE 里这个会话一样"

// ideSettings runs a task that took over an IDE session with the session's
// model and effort (「强度 …」 in the message still sets the effort). It
// reports whether it did: not for another task, or when the session's
// model is not known or not one the account has.
func (s *Scheduler) ideSettings(ctx context.Context, rs *runState, ex executor.Executor, req *executor.Request) bool {
	info := rs.info
	st, ok := s.cfg.Sessions.(SessionSettings)
	if !ok || info.Task.Source != "session_import" || req.SessionID == "" {
		return false
	}
	model, effort := st.SessionSettings(ctx, info.Task.Executor, req.SessionID)
	if model == "" || !s.allowed(model) {
		// Outside the owner's allowed set: route within the set instead of
		// drifting to the session's model.
		return false
	}
	if a, canAsk := ex.(Asker); canAsk {
		if models := s.models(ctx, a, *req); len(models) > 0 && !slices.Contains(models, model) {
			return false
		}
	}
	req.Model = model
	if effort != "" {
		req.Effort = effort
	}
	if rs.dir.effort != "" {
		req.Effort = rs.dir.effort
	}
	rs.model, rs.effort, rs.routeReason, rs.routeTier = req.Model, req.Effort, IDEReason, modelroute.TierOf(model).String()
	return true
}
