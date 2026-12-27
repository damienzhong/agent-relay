package app

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"path/filepath"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/kiroauth"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/setup"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
	"agentrelay/internal/team"
	"agentrelay/internal/teamrun"
)

// 自我进化第三段：先给一个团队试用一天. `agentrelay serve --pilot <id>` is
// the generation on trial, a second background process next to the one
// in use: it looks after one team only (evo_pilot's team_id), its
// dispatches, checks and retros, with its own lock and guard.sock. It has
// no phone, no console, no control.sock: what it has for the owner goes
// into pilot_outbox, which the generation in use posts; the owner's
// actions arrive in the database, so it looks at it every PilotPoll. It
// exits when the trial is no longer running there, or on SIGTERM (its
// dispatches stop and become 待核对, as on any stop).

// PilotPoll is how often the trial process looks at the database.
const PilotPoll = 10 * time.Second

func PilotLockPath(dataDir string) string    { return filepath.Join(dataDir, "agentrelay-pilot.lock") }
func PilotGuardSocket(dataDir string) string { return filepath.Join(dataDir, "guard-pilot.sock") }

// PilotOptions configure RunPilot.
type PilotOptions struct {
	DataDir string
	Version string
	Pilot   int64
	Log     *log.Logger
	// Assembly gives the owner's home, name and the executors (tests).
	Assembly Assembly
}

// RunPilot runs the trial process until ctx ends or the trial does.
func RunPilot(ctx context.Context, o PilotOptions) error {
	if !filepath.IsAbs(o.DataDir) {
		return fmt.Errorf("app: data directory %q is not absolute", o.DataDir)
	}
	l := o.Log
	if l == nil {
		l = log.New(io.Discard, "", 0)
	}
	if err := prepare(o.DataDir); err != nil {
		return err
	}
	lock, err := acquire(PilotLockPath(o.DataDir))
	if err != nil {
		return err
	}
	defer lock.release()
	db, err := store.Open(DatabasePath(o.DataDir))
	if err != nil {
		return err
	}
	defer db.Close()
	teamID, err := pilotTeam(ctx, db, o.Pilot, o.Version)
	if err != nil {
		return err
	}
	exe, err := executable("")
	if err != nil {
		return err
	}
	gsrv, err := guard.Listen(PilotGuardSocket(o.DataDir), guard.Options{Executable: exe, Log: func(line string) { l.Print(line) }})
	if err != nil {
		return err
	}
	defer gsrv.Close()
	r, closeAll, err := o.Assembly.buildPilot(db, o.DataDir, exe, gsrv, teamID, l)
	if err != nil {
		return err
	}
	defer closeAll()
	if err := r.Start(ctx); err != nil {
		return err
	}
	defer r.Close()
	l.Printf("pilot %d: team %d on trial in %s", o.Pilot, teamID, o.Version)
	t := time.NewTicker(PilotPoll)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			l.Printf("pilot %d: stopping", o.Pilot)
			return nil
		case <-t.C:
		}
		if _, err := pilotTeam(ctx, db, o.Pilot, o.Version); err != nil {
			l.Printf("pilot %d: %v; stopping", o.Pilot, err)
			return nil
		}
		pilotStops(ctx, db, r, teamID, l)
	}
}

// pilotTeam is the team of trial id, while it runs this version.
func pilotTeam(ctx context.Context, db *sql.DB, id int64, version string) (int64, error) {
	var teamID int64
	var state, ver string
	err := db.QueryRowContext(ctx, "SELECT team_id,state,version FROM evo_pilot WHERE id=?", id).Scan(&teamID, &state, &ver)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return 0, fmt.Errorf("app: no trial %d", id)
	case err != nil:
		return 0, err
	case state != "running":
		return 0, fmt.Errorf("app: trial %d is %s", id, state)
	case version != "dev" && ver != version:
		return 0, fmt.Errorf("app: trial %d is of %s, this is %s", id, ver, version)
	}
	return teamID, nil
}

// pilotStops stops the dispatches the owner stopped or cancelled in the
// console; one this process does not run is recorded 待核对, as the
// console does for a lost one.
func pilotStops(ctx context.Context, db *sql.DB, r *teamrun.Runner, teamID int64, l *log.Logger) {
	rows, err := db.QueryContext(ctx, "SELECT id,task_id FROM pilot_stop WHERE done=0 ORDER BY id")
	if err != nil {
		l.Printf("pilot: stops: %v", err)
		return
	}
	type req struct{ id, task int64 }
	var rs []req
	for rows.Next() {
		var x req
		if rows.Scan(&x.id, &x.task) == nil {
			rs = append(rs, x)
		}
	}
	rows.Close()
	for _, x := range rs {
		if !r.Stop(x.task) {
			if w, err := team.GetWork(ctx, db, teamID, x.task, ""); err == nil && w.Run != nil && (w.Run.State == "recorded" || w.Run.State == "sent") {
				env := team.Env{Now: time.Now}
				if _, err := team.End(ctx, db, env, w.Run.ID, team.Ending{Kind: "unclear", Code: "lost", Reason: "AgentRelay 里已经没有这次执行的进程"}); err != nil {
					l.Printf("pilot: lost run %d: %v", w.Run.ID, err)
				}
			}
		}
		if _, err := db.ExecContext(ctx, "UPDATE pilot_stop SET done=1 WHERE id=?", x.id); err != nil {
			l.Printf("pilot: stop %d: %v", x.id, err)
		}
	}
}

// outbox writes what the trial has for the owner (kind, the value as
// JSON), for the generation in use to post.
func outbox(db *sql.DB, l *log.Logger) func(ctx context.Context, kind string, v any) {
	return func(ctx context.Context, kind string, v any) {
		b, err := json.Marshal(v)
		if err == nil {
			_, err = db.ExecContext(context.WithoutCancel(ctx), "INSERT INTO pilot_outbox(kind,body,at) VALUES(?,?,?)", kind, string(b), time.Now().UnixMilli())
		}
		if err != nil {
			l.Printf("pilot: outbox %s: %v", kind, err)
		}
	}
}

// buildPilot is the trial process's team runner: the executors (their
// profiles read from the database), the team environments (a setup
// service with no channels, never served) and every post to the outbox.
func (a Assembly) buildPilot(db *sql.DB, dataDir, exe string, gsrv *guard.Server, teamID int64, l *log.Logger) (*teamrun.Runner, func(), error) {
	logf := l.Printf
	appData, err := filepath.EvalSymlinks(dataDir)
	if err != nil {
		return nil, nil, err
	}
	home, userName, tmp, err := a.owner()
	if err != nil {
		return nil, nil, err
	}
	svc, err := setup.New(setup.Config{DB: db, Tasks: task.New(db, time.Now), DataDir: appData, Home: home, User: userName, TmpDir: tmp,
		Executable: exe, PollInterval: 24 * time.Hour, Proxy: netproxy.System, Logf: logf})
	if err != nil {
		return nil, nil, err
	}
	settings := svc.Settings()
	execs := executor.NewRegistry()
	if a.Executors != nil {
		for _, e := range a.Executors {
			if err := execs.Register(e); err != nil {
				svc.Close()
				return nil, nil, err
			}
		}
	} else {
		syncer := &kiroauth.Syncer{Paths: kiroauth.DefaultPaths(home, appData)}
		for _, e := range []executor.Executor{
			&profileKiro{db: db, home: filepath.Join(appData, "kiro-home"), ideHome: filepath.Join(appData, "kiro-home-ide"), guard: gsrv, logf: logf,
				authSync: func(ctx context.Context) error {
					if !settings.KiroIDELogin {
						return nil
					}
					_, err := syncer.Sync(ctx)
					return err
				}},
			&profileCodex{db: db, home: home, effort: a.CodexEffort, logf: logf},
			&profileClaude{db: db, logf: logf},
		} {
			if err := execs.Register(e); err != nil {
				svc.Close()
				return nil, nil, err
			}
		}
	}
	post := outbox(db, l)
	bundle, _ := AppBundle(exe)
	proxy := func(ctx context.Context) netproxy.Settings { return setup.ProxyFor(ctx, settings, netproxy.System) }
	r := teamrun.New(teamrun.Config{DB: db, Executors: execs, Env: svc.TeamEnv, KiroSession: svc.KiroSession, OwnFolder: svc.OwnFolder,
		Home: home, User: userName, TmpDir: tmp, Lang: settings.Lang, AppData: appData, AppBundle: bundle, Proxy: proxy,
		Notice:   func(ctx context.Context, text string) { post(ctx, "notice", text) },
		Progress: func(ctx context.Context, text string) { post(ctx, "progress", text) },
		Result:   func(ctx context.Context, c team.Card) { post(ctx, "result", c) },
		Check:    func(ctx context.Context, c team.CheckCard) { post(ctx, "check", c) },
		Retro:    func(ctx context.Context, r team.Retro) { post(ctx, "retro", r) },
		Scope:    func() team.Scope { return team.Scope{Only: teamID} },
		Pilot:    true, Poll: PilotPoll, Logf: logf})
	return r, func() { svc.Close() }, nil
}

// TeamPosts are the generation in use's posts of what a team runner has
// for the owner, for the trial process's outbox too.
type TeamPosts struct {
	Notice, Progress func(ctx context.Context, text string)
	Result           func(ctx context.Context, c team.Card)
	Check            func(ctx context.Context, c team.CheckCard)
	Retro            func(ctx context.Context, r team.Retro)
}

// DrainPilot posts what the trial process left in the outbox, once each.
func DrainPilot(ctx context.Context, db *sql.DB, p TeamPosts, logf func(string, ...any)) {
	rows, err := db.QueryContext(ctx, "SELECT id,kind,body FROM pilot_outbox WHERE sent=0 ORDER BY id LIMIT 50")
	if err != nil {
		logf("app: pilot outbox: %v", err)
		return
	}
	type item struct {
		id         int64
		kind, body string
	}
	var items []item
	for rows.Next() {
		var x item
		if rows.Scan(&x.id, &x.kind, &x.body) == nil {
			items = append(items, x)
		}
	}
	rows.Close()
	for _, x := range items {
		// Marked first: a post that fails is not posted twice.
		if _, err := db.ExecContext(ctx, "UPDATE pilot_outbox SET sent=1 WHERE id=? AND sent=0", x.id); err != nil {
			logf("app: pilot outbox %d: %v", x.id, err)
			continue
		}
		var err error
		switch x.kind {
		case "notice", "progress":
			var s string
			if err = json.Unmarshal([]byte(x.body), &s); err == nil {
				if x.kind == "notice" && p.Notice != nil {
					p.Notice(ctx, s)
				} else if p.Progress != nil {
					p.Progress(ctx, s)
				}
			}
		case "result":
			var c team.Card
			if err = json.Unmarshal([]byte(x.body), &c); err == nil && p.Result != nil {
				p.Result(ctx, c)
			}
		case "check":
			var c team.CheckCard
			if err = json.Unmarshal([]byte(x.body), &c); err == nil && p.Check != nil {
				p.Check(ctx, c)
			}
		case "retro":
			var r team.Retro
			if err = json.Unmarshal([]byte(x.body), &r); err == nil && p.Retro != nil {
				p.Retro(ctx, r)
			}
		default:
			err = fmt.Errorf("unknown kind %q", x.kind)
		}
		if err != nil {
			logf("app: pilot outbox %d: %v", x.id, err)
		}
	}
}
