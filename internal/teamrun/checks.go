package teamrun

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// 长期团队的定期检查 (v7 第 7 步): the loop keeps a timer for the next
// check of every long-term team (team.Dues, from the clock and the saved
// times alone); when it fires the team's member is run once in its own
// session to read the key results. A check holds one of the MaxRunning
// places like a dispatch, never runs beside a dispatch of the same
// member, may only read (writing only in the temporary and cache
// folders), and never waits for the owner.

// checkKey is a check's key in Runner.running (dispatches use the task).
func checkKey(id int64) int64 { return -id }

// passChecks starts the checks due now and returns when the next falls due
// (zero: none).
func (r *Runner) passChecks() time.Time {
	now := r.cfg.Now()
	dues, next, err := team.Dues(r.ctx, r.cfg.DB, now)
	if err != nil {
		r.cfg.Logf("teamrun: checks due: %v", err)
		return time.Time{}
	}
	sc := r.scope()
	for _, d := range dues {
		if !sc.Has(d.Team) {
			continue
		}
		c, err := team.PrepareCheck(r.ctx, r.cfg.DB, d, dayStart(now))
		if err != nil {
			r.cfg.Logf("teamrun: check of team %d: %v", d.Team, err)
			continue
		}
		if c == nil {
			continue
		}
		r.mu.Lock()
		busy := r.closed || c.Problem == "" && (c.Busy || len(r.running) >= r.cfg.MaxRunning || r.checking[c.Member.ID] || r.dispatching[c.Member.ID] > 0)
		if !busy && c.Problem == "" {
			r.checking[c.Member.ID] = true // held from here: no dispatch of the member starts
		}
		r.mu.Unlock()
		if busy {
			// The member's dispatch, or a free place, wakes the loop when
			// it ends; the check is still due then.
			continue
		}
		held := c.Problem == ""
		let := func() {
			if held {
				r.mu.Lock()
				delete(r.checking, c.Member.ID)
				r.mu.Unlock()
			}
		}
		if c.Problem == "" {
			c.Problem = r.connected(r.ctx, c.Member.Tool, c.Member.Model)
		}
		var ws workspace
		if c.Problem == "" {
			ws, c.Problem = r.workspaceOf(r.ctx, c.Member.Tool, c.Team.Project)
		}
		ws.folder = c.Team.Project
		if c.Problem == "" && c.Member.Tool == "kiro" {
			if c.Session == "" && r.cfg.OwnFolder != nil {
				ws.folder = r.cfg.OwnFolder(c.Team.Project)
			} else if c.Session != "" && r.cfg.KiroSession != nil {
				if f, ok := r.cfg.KiroSession(c.Team.Project, c.Session); ok {
					ws.folder = f
				} else if c.Own {
					_ = team.ForgetOwn(r.ctx, r.cfg.DB, c.Member.ID, c.Session)
					c.Session = ""
				} else {
					c.Problem = "找不到成员绑定的 Kiro 会话了，这次没有检查。请在成员配置里重新选择会话，或改用专属会话。"
				}
			}
		}
		ok, err := team.StartCheck(r.ctx, r.cfg.DB, c, now)
		if err != nil || !ok {
			if err != nil {
				r.cfg.Logf("teamrun: start check of team %d: %v", d.Team, err)
			}
			let()
			continue
		}
		if c.Problem == "" {
			if err := team.Receipt(r.ctx, r.cfg.DB, "check", c.ID, c.Rules); err != nil {
				r.cfg.Logf("teamrun: memory receipt of check %d: %v", c.ID, err)
			}
		}
		if c.Problem != "" {
			let()
			r.cfg.Logf("teamrun: check %d of team %d skipped: %s", c.ID, c.Team.ID, c.Problem)
			r.postCheck(r.ctx, c, team.Report{ID: c.ID, Kind: c.Kind, At: c.At.UnixMilli(), State: "skipped", Error: c.Problem}, false)
			continue
		}
		ctx, cancel := context.WithCancel(r.ctx)
		r.mu.Lock()
		r.running[checkKey(c.ID)] = &live{cancel: cancel}
		r.wg.Add(1)
		r.mu.Unlock()
		go func(c *team.LongCheck, ws workspace) {
			defer r.wg.Done()
			defer func() {
				cancel()
				r.mu.Lock()
				delete(r.running, checkKey(c.ID))
				delete(r.checking, c.Member.ID)
				r.mu.Unlock()
				r.Wake()
			}()
			r.runCheck(ctx, c, ws)
		}(c, ws)
	}
	return next
}

// runCheck runs check c in its member's session and records the report.
func (r *Runner) runCheck(ctx context.Context, c *team.LongCheck, ws workspace) {
	bg := context.WithoutCancel(ctx)
	e := r.readOnly(ctx, readTurn{key: c.ID, base: team.CheckBase, what: "检查", name: "team-check-", code: c.Team.Name + " 的定期检查",
		member: c.Member, session: c.Session, project: c.Team.Project, prompt: c.Prompt, ws: ws,
		setSession: func(sid string) { _ = team.CheckSession(bg, r.cfg.DB, c, sid) }})
	rep, err := team.EndCheck(bg, r.cfg.DB, c, e, r.cfg.Now())
	if err != nil {
		r.cfg.Logf("teamrun: end check %d: %v", c.ID, err)
		return
	}
	r.postCheck(bg, c, rep, rep.Over > 0)
}

// readTurn is one read-only turn of a member outside a team task (a
// long-term team's check, a retrospective): key and base make its
// executor request ids (base+key), name its inbox folder, code names it in
// a device refusal.
type readTurn struct {
	key, base  int64
	what, name string
	code       string
	member     team.Member
	session    string
	project    string
	prompt     string
	ws         workspace
	setSession func(sid string)
}

// readOnly runs t: the member's own session, the team's rules, never the
// owner's 完全权限; nothing in the project is written (only the temporary
// and cache folders), nothing waits for the owner.
func (r *Runner) readOnly(ctx context.Context, t readTurn) team.Ended {
	m, ws := t.member, t.ws
	ex, _ := r.cfg.Executors.Get(executor.ID(m.Tool))
	inbox := filepath.Join(r.cfg.AppData, "inbox", t.name+strconv.FormatInt(t.key, 10))
	if err := os.MkdirAll(inbox, 0o700); err != nil {
		return team.Ended{Error: "AgentRelay 没能准备" + t.what + "用的目录。"}
	}
	pe := policy.Env{Home: r.cfg.Home, AppDataDir: r.cfg.AppData, AppBundle: r.cfg.AppBundle, TempDir: r.cfg.TmpDir,
		CacheDir: executor.CacheDir(r.cfg.AppData), WorkspaceKind: policy.WorkspaceKind(ws.kind), Workspace: t.project,
		DefaultBranch: ws.branch, Inbox: inbox, Loose: m.Tool == "kiro", MoreTemp: []string{sharedTmp}, ExportsToTemp: true}
	outputs := func(sid string) []string {
		if m.Tool != "kiro" || sid == "" {
			return nil
		}
		return sessionOutputs(r.cfg.AppData, r.cfg.Home, ws.folder, sid)
	}
	pe.Readable = outputs(t.session)
	pol, err := policy.New(pe)
	if err != nil {
		return team.Ended{Error: "AgentRelay 没能准备这个项目的权限规则。"}
	}
	run := t.base - team.RunBase + t.key // the resources' key: never a team_run id
	// Only reads: the answer is the reply, nothing in the project is
	// written (the report is no file).
	j := &judge{pol: pol, report: filepath.Join(inbox, ".none"), project: t.project, writable: []string{r.cfg.TmpDir, executor.CacheDir(r.cfg.AppData), sharedTmp},
		res: r.res, run: run, code: t.code, sid: t.session, only: msgOnlyRead}
	j.rebuild = func(sid string) (*policy.Policy, error) {
		e := pe
		e.Readable = outputs(sid)
		return policy.New(e)
	}
	defer r.res.release(run)
	kind, prompt := ws.kind, t.prompt
	if ws.folder != t.project {
		kind = "plain"
		prompt = "注意：这个会话是在上级文件夹 " + ws.folder + " 里打开的，当前目录不是项目。\n" + prompt
		j.session, j.home = ws.folder, r.cfg.Home
		j.readable = []string{t.project, r.cfg.TmpDir, executor.CacheDir(r.cfg.AppData), inbox}
	}
	ports := ""
	if first, ok := r.res.ports(run); ok {
		ports = fmt.Sprintf("%d-%d", first, first+PortsPerRun-1)
		prompt += portsPrompt(first)
	}
	var proxy netproxy.Settings
	if r.cfg.Proxy != nil {
		proxy = r.cfg.Proxy(ctx)
	}
	req := executor.Request{
		Task: t.base + t.key, Run: t.base + t.key, Workspace: ws.folder, Kind: executor.WorkspaceKind(kind),
		Inbox: inbox, SessionID: t.session, Prompt: prompt,
		Env: executor.Env{Path: ws.path, Home: r.cfg.Home, User: r.cfg.User, TmpDir: r.cfg.TmpDir, Lang: r.cfg.Lang,
			DataDir: r.cfg.AppData, Proxy: proxy, Ports: ports},
		Project: t.project,
		Model:   m.Model, Effort: m.Effort, OwnModel: true,
		FullAccess: false, Loose: m.Tool == "kiro", ModelCheck: m.Tool == "kiro",
	}
	rctx, cancel := context.WithTimeout(ctx, r.cfg.Limit)
	defer cancel()
	cb := executor.Callbacks{
		Started: func(int, time.Time) error { return nil },
		Judge:   j.decide,
		Session: func(sid string) {
			j.setSession(sid)
			if sid != t.session {
				t.setSession(sid)
			}
		},
	}
	res, runErr := ex.Run(rctx, req, cb)
	if res.SessionID != "" && res.SessionID != t.session {
		t.setSession(res.SessionID)
	}
	e := team.Ended{OK: runErr == nil && res.Outcome == executor.Succeeded && rctx.Err() == nil, Reply: res.Reply, Credits: res.Credits}
	switch {
	case e.OK:
	case runErr != nil:
		e.Error = "AgentRelay 和 " + toolName(m.Tool) + " 的连接中途断了"
	case res.Outcome == executor.Cancelled && ctx.Err() != nil:
		e.Error = "AgentRelay 退出时这次" + t.what + "还没做完"
	case res.Outcome == executor.Cancelled:
		e.Error = fmt.Sprintf("超过 %s 还没做完，已停下", durationText(r.cfg.Limit))
	case res.Outcome == executor.Failed:
		e.Error = failReason(res.ErrorCode, m.Tool)
	default:
		e.Error = "这一轮没有正常结束"
	}
	if e.OK && j.refused > 0 && strings.TrimSpace(res.Reply) == "" {
		e.OK, e.Error = false, "它想做的操作超出了只读范围，已拒绝，没有写出结果"
	}
	return e
}

// postCheck sends the report to the phone: a check over the line at once
// (also at night when the team says so), any other report as progress
// (held at night), nothing for an all-clear daily check of a quiet team.
func (r *Runner) postCheck(ctx context.Context, c *team.LongCheck, rep team.Report, over bool) {
	if rep.State == "done" && !over && rep.Kind == "daily" && c.Long.Quiet {
		return
	}
	if r.cfg.Check != nil {
		card, err := team.CardOf(ctx, r.cfg.DB, rep.ID, r.cfg.Now().Location())
		if err == nil {
			r.cfg.Check(ctx, card)
			if err := team.CheckSent(ctx, r.cfg.DB, rep.ID); err != nil {
				r.cfg.Logf("teamrun: check %d sent: %v", rep.ID, err)
			}
			return
		}
		r.cfg.Logf("teamrun: card of check %d: %v", rep.ID, err)
	}
	text := team.CheckText(c.Team.Name, rep, r.cfg.Now().Location())
	if over && c.Long.Night {
		r.notice(ctx, text)
	} else {
		r.progress(ctx, text)
	}
	if err := team.CheckSent(ctx, r.cfg.DB, rep.ID); err != nil {
		r.cfg.Logf("teamrun: check %d sent: %v", rep.ID, err)
	}
}
