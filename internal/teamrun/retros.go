package teamrun

import (
	"context"

	"agentrelay/internal/team"
)

// 复盘 (v7 第 8 步): a need done (closed or released) gets its retro: the
// numbers from the records at once, then one read-only turn of the team's
// product member for where it got stuck, what went well and proposals
// (which wait in 技能与记忆 for the owner). Like a check it holds one of the
// MaxRunning places and never runs beside the member's own dispatch.

func retroKey(id int64) int64 { return -(1 << 40) - id }

// passRetros starts the retros of the needs done since the last pass.
func (r *Runner) passRetros() {
	ids, err := team.DoneNeeds(r.ctx, r.cfg.DB)
	if err == nil {
		ids, err = team.InScope(r.ctx, r.cfg.DB, r.scope(), ids)
	}
	if err != nil {
		r.cfg.Logf("teamrun: done needs: %v", err)
		return
	}
	for _, id := range ids {
		r.mu.Lock()
		full := r.closed || len(r.running) >= r.cfg.MaxRunning
		r.mu.Unlock()
		if full {
			return
		}
		j, err := team.StartRetro(r.ctx, r.cfg.DB, id, r.cfg.Now())
		if err != nil {
			r.cfg.Logf("teamrun: retro of %s: %v", team.Code(id), err)
			continue
		}
		if j == nil || j.Busy {
			continue // recorded before, or the member is on a dispatch
		}
		if j.Problem != "" {
			r.postRetro(r.ctx, j.ID)
			continue
		}
		r.mu.Lock()
		busy := r.checking[j.Member.ID] || r.dispatching[j.Member.ID] > 0
		if !busy {
			r.checking[j.Member.ID] = true
		}
		r.mu.Unlock()
		problem := ""
		if busy {
			problem = "成员正好在忙，这次复盘只有本机算的数。"
		}
		if problem == "" {
			problem = r.connected(r.ctx, j.Member.Tool, j.Member.Model)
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
					problem = "找不到成员绑定的 Kiro 会话了，复盘只有本机算的数。"
				}
			}
		}
		if problem != "" {
			if !busy {
				r.mu.Lock()
				delete(r.checking, j.Member.ID)
				r.mu.Unlock()
			}
			if err := team.EndRetro(r.ctx, r.cfg.DB, j, team.Ended{Error: problem}, r.handoffOf(j.Team.ID), r.cfg.Now()); err != nil {
				r.cfg.Logf("teamrun: end retro %d: %v", j.ID, err)
			}
			r.postRetro(r.ctx, j.ID)
			continue
		}
		ctx, cancel := context.WithCancel(r.ctx)
		r.mu.Lock()
		r.running[retroKey(j.ID)] = &live{cancel: cancel}
		r.wg.Add(1)
		r.mu.Unlock()
		go func(j *team.RetroJob, ws workspace) {
			defer r.wg.Done()
			defer func() {
				cancel()
				r.mu.Lock()
				delete(r.running, retroKey(j.ID))
				delete(r.checking, j.Member.ID)
				r.mu.Unlock()
				r.Wake()
			}()
			bg := context.WithoutCancel(ctx)
			e := r.readOnly(ctx, readTurn{key: j.ID, base: team.RetroBase, what: "复盘", name: "team-retro-", code: j.Team.Name + " 的复盘",
				member: j.Member, session: j.Session, project: j.Team.Project, prompt: j.Prompt, ws: ws,
				setSession: func(sid string) { _ = team.RetroSession(bg, r.cfg.DB, j, sid) }})
			if err := team.EndRetro(bg, r.cfg.DB, j, e, r.handoffOf(j.Team.ID), r.cfg.Now()); err != nil {
				r.cfg.Logf("teamrun: end retro %d: %v", j.ID, err)
				return
			}
			r.postRetro(bg, j.ID)
		}(j, ws)
	}
}

// handoffOf is team's handoff folder ("" when it cannot be had).
func (r *Runner) handoffOf(teamID int64) string {
	env, err := r.cfg.Env(r.ctx, teamID)
	if err != nil || env.Folder() != nil {
		return ""
	}
	return env.Handoff
}

// postRetro sends retro id to the phone (a card with 全部采纳 and 都不要
// when proposals wait).
func (r *Runner) postRetro(ctx context.Context, id int64) {
	rt, err := team.GetRetro(ctx, r.cfg.DB, id)
	if err != nil {
		r.cfg.Logf("teamrun: retro %d: %v", id, err)
		return
	}
	if r.cfg.Retro != nil {
		r.cfg.Retro(ctx, rt)
	} else {
		r.progress(ctx, "复盘 · "+rt.Title+"\n"+team.RetroText(rt))
	}
	// A need done: the members' numbers changed; a better tool for one may
	// be proposed (分工提议), and accepted changes waiting for it go on.
	if err := team.ProposeMembers(ctx, r.cfg.DB, r.cfg.Now()); err != nil {
		r.cfg.Logf("teamrun: member proposals: %v", err)
	}
	if _, err := r.cfg.DB.ExecContext(ctx, "UPDATE team_retro SET sent=1 WHERE id=?", id); err != nil {
		r.cfg.Logf("teamrun: retro %d sent: %v", id, err)
	}
}
