package teamrun

import (
	"context"

	"agentrelay/internal/team"
)

// 团队管家 (v26 16a): a recommendation is one read-only turn of the
// butler's model in the project, in a new session. It holds none of the
// MaxRunning places (the owner is waiting for it, and it only reads); a
// turn that does not end in team.ButlerLimit falls back to the words.

// Recommend starts the turn of recommendation id in the background. false:
// the runner is closing.
func (r *Runner) Recommend(id int64) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false
	}
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		r.recommend(r.ctx, id)
	}()
	return true
}

func (r *Runner) recommend(ctx context.Context, id int64) {
	bg := context.WithoutCancel(ctx)
	end := func(e team.Ended, sid string) {
		if _, err := team.EndRec(bg, r.cfg.DB, id, e, sid, r.cfg.Now()); err != nil {
			r.cfg.Logf("teamrun: end recommendation %d: %v", id, err)
		}
	}
	t, err := team.PrepareRec(ctx, r.cfg.DB, id, r.cfg.Now())
	if err != nil {
		r.cfg.Logf("teamrun: recommendation %d: %v", id, err)
		end(team.Ended{Error: "AgentRelay 没能给管家备好材料"}, "")
		return
	}
	if t == nil {
		return
	}
	m := team.Member{Name: "管家", Role: "butler", Tool: t.Rec.Tool, Model: t.Rec.Model, Effort: t.Rec.Effort}
	if problem := r.connected(ctx, m.Tool); problem != "" {
		end(team.Ended{Error: problem}, "")
		return
	}
	ws, problem := r.workspaceOf(ctx, m.Tool, t.Project)
	if problem != "" {
		end(team.Ended{Error: problem}, "")
		return
	}
	ws.folder = t.Project
	if m.Tool == "kiro" && r.cfg.OwnFolder != nil {
		ws.folder = r.cfg.OwnFolder(t.Project)
	}
	rctx, cancel := context.WithTimeout(ctx, team.ButlerLimit)
	defer cancel()
	sid := ""
	e := r.readOnly(rctx, readTurn{key: id, base: team.ButlerBase, what: "推荐", name: "team-butler-", code: t.Team + " 的管家推荐",
		member: m, project: t.Project, prompt: t.Prompt, ws: ws,
		setSession: func(s string) {
			sid = s
			if err := team.RecSession(bg, r.cfg.DB, id, s); err != nil {
				r.cfg.Logf("teamrun: recommendation %d session: %v", id, err)
			}
		}})
	if !e.OK && rctx.Err() == context.DeadlineExceeded {
		e.Error = "管家想得太久，没有想完"
	}
	end(e, sid)
}
