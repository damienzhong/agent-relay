package teamrun

import (
	"context"
	"time"

	"agentrelay/internal/team"
)

// 自我进化 (v7 第 9 步): the weekly improvement plan, written by the
// evolution team's product member in one read-only turn, like a retro.

func evoKey(id int64) int64 { return -(1 << 41) - id }

// PlanNow starts a plan now (现在出计划) when none is running; it says why
// not otherwise ("" when it started).
func (r *Runner) PlanNow() string {
	return r.passEvo(true)
}

// passEvo starts this week's plan when it is due (force: now).
func (r *Runner) passEvo(force bool) string {
	used, limit := 0.0, 0.0
	if r.cfg.Quota != nil {
		used, limit = r.cfg.Quota()
	}
	r.mu.Lock()
	full := r.closed || len(r.running) >= r.cfg.MaxRunning
	r.mu.Unlock()
	if full {
		return "现在团队都在忙，过一会儿再点。"
	}
	j, err := team.StartEvoPlan(r.ctx, r.cfg.DB, force, used, limit, r.cfg.Now())
	if err != nil {
		r.cfg.Logf("teamrun: evolution plan: %v", err)
		return "没能开始出计划，请看日志。"
	}
	if j == nil {
		if force {
			return "已经在出计划了。"
		}
		return ""
	}
	if j.Busy {
		return "产品成员「" + j.Member.Name + "」正在做别的活，做完再点。"
	}
	if j.Problem != "" {
		r.postEvo(r.ctx)
		return j.Problem
	}
	r.mu.Lock()
	busy := r.checking[j.Member.ID] || r.dispatching[j.Member.ID] > 0
	if !busy {
		r.checking[j.Member.ID] = true
	}
	r.mu.Unlock()
	problem := ""
	if busy {
		problem = "产品成员正好在忙，这次没出计划。"
	}
	if problem == "" {
		problem = r.connected(r.ctx, j.Member.Tool)
	}
	var ws workspace
	if problem == "" {
		ws, problem = r.workspaceOf(r.ctx, j.Member.Tool, j.Team.Project)
	}
	ws.folder = j.Team.Project
	if problem == "" && j.Member.Tool == "kiro" {
		if j.Session == "" && r.cfg.OwnFolder != nil {
			ws.folder = r.cfg.OwnFolder(j.Team.Project)
		} else if j.Session != "" && r.cfg.KiroSession != nil {
			if f, ok := r.cfg.KiroSession(j.Team.Project, j.Session); ok {
				ws.folder = f
			} else if j.Own {
				_ = team.ForgetOwn(r.ctx, r.cfg.DB, j.Member.ID, j.Session)
				j.Session = ""
			} else {
				problem = "找不到产品成员绑定的 Kiro 会话了。"
			}
		}
	}
	if problem != "" {
		if !busy {
			r.mu.Lock()
			delete(r.checking, j.Member.ID)
			r.mu.Unlock()
		}
		if err := team.EndEvoPlan(r.ctx, r.cfg.DB, j, team.Ended{Error: problem}, r.cfg.Now()); err != nil {
			r.cfg.Logf("teamrun: end plan %d: %v", j.ID, err)
		}
		r.postEvo(r.ctx)
		return problem
	}
	ctx, cancel := context.WithCancel(r.ctx)
	r.mu.Lock()
	r.running[evoKey(j.ID)] = &live{cancel: cancel}
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		defer func() {
			cancel()
			r.mu.Lock()
			delete(r.running, evoKey(j.ID))
			delete(r.checking, j.Member.ID)
			r.mu.Unlock()
			r.Wake()
		}()
		bg := context.WithoutCancel(ctx)
		e := r.readOnly(ctx, readTurn{key: j.ID, base: team.EvoBase, what: "改进计划", name: "team-evo-", code: j.Team.Name + " 的改进计划",
			member: j.Member, session: j.Session, project: j.Team.Project, prompt: j.Prompt, ws: ws,
			setSession: func(sid string) { _ = team.EvoPlanSession(bg, r.cfg.DB, j, sid) }})
		if err := team.EndEvoPlan(bg, r.cfg.DB, j, e, r.cfg.Now()); err != nil {
			r.cfg.Logf("teamrun: end plan %d: %v", j.ID, err)
			return
		}
		r.postEvo(bg)
	}()
	return ""
}

// postEvo sends the plans not sent yet to the phone.
func (r *Runner) postEvo(ctx context.Context) {
	ps, err := team.EvoPlansUnsent(ctx, r.cfg.DB)
	if err != nil {
		r.cfg.Logf("teamrun: plans to send: %v", err)
		return
	}
	for _, p := range ps {
		if r.cfg.Evo != nil {
			r.cfg.Evo(ctx, p)
		} else {
			r.progress(ctx, "进化 · 本周改进计划\n"+team.EvoPlanText(p))
		}
	}
}

// nextEvo is when this week's plan is due next (zero: none to wait for).
func (r *Runner) nextEvo() time.Time {
	now := r.cfg.Now()
	week := team.EvoWeek(now).AddDate(0, 0, 7)
	return week
}
