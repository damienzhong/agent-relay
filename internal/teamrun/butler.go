package teamrun

import (
	"context"
	"time"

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
	var models map[string][]string
	if r.cfg.Models != nil {
		models = r.cfg.Models(ctx)
	}
	end := func(e team.Ended, sid string) {
		rec, err := team.EndRecWith(bg, r.cfg.DB, id, e, sid, r.cfg.Now(), models)
		if err != nil {
			r.cfg.Logf("teamrun: end recommendation %d: %v", id, err)
			return
		}
		// Asked from the phone: its card, once.
		if rec.Source == "phone" && rec.State == "ready" && r.cfg.ButlerRec != nil {
			if ok, _ := team.RecPosted(bg, r.cfg.DB, id, r.cfg.Now()); ok {
				r.cfg.ButlerRec(bg, rec)
			}
		}
	}
	t, err := team.PrepareRec(ctx, r.cfg.DB, id, r.cfg.Now(), models)
	if err != nil {
		r.cfg.Logf("teamrun: recommendation %d: %v", id, err)
		end(team.Ended{Error: "AgentRelay 没能给管家备好材料"}, "")
		return
	}
	if t == nil {
		return
	}
	m := team.Member{Name: "管家", Role: "butler", Tool: t.Rec.Tool, Model: t.Rec.Model, Effort: t.Rec.Effort}
	if problem := r.connected(ctx, m.Tool, m.Model); problem != "" {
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

func (r *Runner) quiet() bool { return r.cfg.Quiet != nil && r.cfg.Quiet() }

// butlerLoop applies the butler's rules every ButlerEvery.
func (r *Runner) butlerLoop() {
	defer r.wg.Done()
	every := r.cfg.ButlerEvery
	if every == 0 {
		every = time.Minute
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		select {
		case <-r.ctx.Done():
			return
		case <-t.C:
		}
		r.Coordinate(r.ctx)
	}
}

// Coordinate applies the butler's rules once: what it did is posted (as
// progress), what it asks is posted unless it is the night hours (then in
// the first pass after).
func (r *Runner) Coordinate(ctx context.Context) {
	quiet := r.quiet()
	ns, err := team.Coordinate(ctx, r.cfg.DB, r.cfg.Env, r.cfg.Now(), r.scope(), quiet)
	if err != nil {
		r.cfg.Logf("teamrun: butler: %v", err)
	}
	moved := false
	for _, n := range ns {
		if n.Kind == "done" {
			moved = true
			r.postNote(ctx, n)
		}
	}
	if !quiet {
		asks, err := team.UnpostedAsks(ctx, r.cfg.DB, r.scope())
		if err != nil {
			r.cfg.Logf("teamrun: butler asks: %v", err)
		}
		for _, n := range asks {
			r.postNote(ctx, n)
		}
	}
	if moved {
		r.Wake()
	}
}

// postNote posts n and marks it posted.
func (r *Runner) postNote(ctx context.Context, n team.BNote) {
	if r.cfg.ButlerNote == nil {
		return
	}
	if n.Kind == "ask" && r.quiet() {
		return // the morning's first pass posts it
	}
	r.cfg.ButlerNote(context.WithoutCancel(ctx), n)
	if err := team.NotePosted(context.WithoutCancel(ctx), r.cfg.DB, n.ID, r.cfg.Now()); err != nil {
		r.cfg.Logf("teamrun: butler note %d posted: %v", n.ID, err)
	}
}

// Answer starts the turn of question id (问管家) in the background.
// false: the runner is closing.
func (r *Runner) Answer(id int64) bool {
	r.mu.Lock()
	if r.closed {
		r.mu.Unlock()
		return false
	}
	r.wg.Add(1)
	r.mu.Unlock()
	go func() {
		defer r.wg.Done()
		r.answer(r.ctx, id)
	}()
	return true
}

func (r *Runner) answer(ctx context.Context, id int64) {
	bg := context.WithoutCancel(ctx)
	end := func(e team.Ended, sid string) {
		n, err := team.EndQA(bg, r.cfg.DB, id, e, sid, r.cfg.Now())
		if err != nil {
			r.cfg.Logf("teamrun: end answer %d: %v", id, err)
			return
		}
		if n.Source == "phone" {
			r.postNote(bg, n)
		}
	}
	n, err := team.NoteByID(ctx, r.cfg.DB, id)
	if err != nil {
		r.cfg.Logf("teamrun: answer %d: %v", id, err)
		return
	}
	env, err := r.cfg.Env(ctx, n.Team)
	if err != nil {
		end(team.Ended{Error: "AgentRelay 读不到这个团队的配置"}, "")
		return
	}
	t, err := team.PrepareQA(ctx, r.cfg.DB, env, id, r.cfg.Now())
	if err != nil {
		r.cfg.Logf("teamrun: answer %d: %v", id, err)
		end(team.Ended{Error: "AgentRelay 没能给管家备好材料"}, "")
		return
	}
	if t == nil {
		return
	}
	m := team.Member{Name: "管家", Role: "butler", Tool: t.Note.Tool, Model: t.Note.Model, Effort: t.Note.Effort}
	if problem := r.connected(ctx, m.Tool, m.Model); problem != "" {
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
	e := r.readOnly(rctx, readTurn{key: id, base: team.ButlerQABase, what: "回答", name: "team-butlerqa-", code: t.Team + " 的管家回答",
		member: m, project: t.Project, prompt: t.Prompt, ws: ws,
		setSession: func(s string) {
			sid = s
			_ = team.QASession(bg, r.cfg.DB, id, s)
		}})
	if !e.OK && rctx.Err() == context.DeadlineExceeded {
		e.Error = "管家想得太久，没有想完"
	}
	end(e, sid)
}
