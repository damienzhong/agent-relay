package app

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/guard"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/setup"
	"agentrelay/internal/skills"
	"agentrelay/internal/team"
)

// cliOf returns the CLI path and home directory a run uses: those of the
// executor_profile on the task's line when the line still runs the task's
// executor, otherwise the newest profile of that executor with the task's
// config version, otherwise the newest of that executor (a task is never
// moved to another executor; design「进度」: 切换完成前收到的新消息仍走生效配置).
//
// An AI team dispatch (run IDs from team.RunBase on) has no run row: it
// uses the newest profile of exec whose login passed, the one on a line
// first.
func cliOf(ctx context.Context, db *sql.DB, exec executor.ID, runID int64) (cli, home string, err error) {
	if runID >= team.RunBase {
		err = db.QueryRowContext(ctx, `SELECT e.cli_path, e.home_dir FROM executor_profile e WHERE e.executor = ? AND e.login_state = 'passed'
			ORDER BY EXISTS (SELECT 1 FROM setup_profile p WHERE p.effective = 1 AND p.executor_profile_id = e.id) DESC, e.id DESC LIMIT 1`, string(exec)).Scan(&cli, &home)
		if errors.Is(err, sql.ErrNoRows) {
			return "", "", fmt.Errorf("app: team run %d: no %s profile", runID-team.RunBase, exec)
		}
		return cli, home, err
	}
	err = db.QueryRowContext(ctx, `SELECT e.cli_path, e.home_dir FROM run x JOIN task t ON t.id = x.task_id
		JOIN executor_profile e ON e.executor = t.executor
		WHERE x.id = ?
		ORDER BY EXISTS (SELECT 1 FROM setup_profile p WHERE p.binding_id = t.binding_id AND p.effective = 1
			AND p.executor_profile_id = e.id) DESC,
			(e.config_version = t.executor_config_version) DESC, e.id DESC LIMIT 1`, runID).Scan(&cli, &home)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("app: run %d: no executor profile", runID)
	}
	return cli, home, err
}

// profileKiro is the Kiro executor of the registry: each run uses the
// kiro-cli of its profile (one kiro.Executor per CLI path, all with the
// dedicated KIRO_HOME), so a CLI the setup page picks later is used without
// a restart.
type profileKiro struct {
	db       *sql.DB
	home     string // the dedicated KIRO_HOME
	ideHome  string // the KIRO_HOME that shares the owner's sessions and MCP servers (kiro.Executor.IDEHome)
	guard    *guard.Server
	authSync func(context.Context) error
	logf     func(format string, args ...any)

	mu    sync.Mutex
	byBin map[string]*kiro.Executor
}

func (p *profileKiro) ID() executor.ID { return kiro.ID }

func (p *profileKiro) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	e, err := p.executor(ctx, req)
	if err != nil {
		return executor.Result{}, err
	}
	req.Skills = runSkills(ctx, p.db, kiro.ID, req, p.logf)
	return e.Run(ctx, req, cb)
}

// runSkills is what 「技能」 gives a run of exec. When it cannot be read the
// run goes on as without the page.
func runSkills(ctx context.Context, db *sql.DB, exec executor.ID, req executor.Request, logf func(string, ...any)) *executor.SkillSet {
	project := req.Project
	if project == "" {
		project = req.Workspace
	}
	set, err := skills.ForRun(ctx, db, req.Env.Home, project, req.Workspace, string(exec))
	if err != nil {
		if logf != nil {
			logf("app: skills of a %s run: %v", exec, err)
		}
		return nil
	}
	return set
}

var _ scheduler.Asker = (*profileKiro)(nil)

// Ask and ListModels are scheduler.Asker with the run's kiro-cli.
func (p *profileKiro) Ask(ctx context.Context, req executor.Request, prompt, model, effort string) (executor.Answer, error) {
	e, err := p.executor(ctx, req)
	if err != nil {
		return executor.Answer{}, err
	}
	return e.Ask(ctx, req.Env, prompt, model, effort)
}

func (p *profileKiro) ListModels(ctx context.Context, req executor.Request) ([]string, string, error) {
	e, err := p.executor(ctx, req)
	if err != nil {
		return nil, "", err
	}
	return e.ListModels(ctx, req.Env)
}

// executor is the kiro.Executor of the run's kiro-cli.
func (p *profileKiro) executor(ctx context.Context, req executor.Request) (*kiro.Executor, error) {
	bin, _, err := cliOf(ctx, p.db, kiro.ID, req.Run)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	if p.byBin == nil {
		p.byBin = map[string]*kiro.Executor{}
	}
	e := p.byBin[bin]
	if e == nil {
		e = &kiro.Executor{Bin: bin, KiroHome: p.home, IDEHome: p.ideHome, Guard: p.guard, AuthSync: p.authSync}
		p.byBin[bin] = e
	}
	p.mu.Unlock()
	return e, nil
}

// profileCodex is the Codex executor of the registry: each run uses the
// codex CLI and CODEX_HOME of its profile. codexapp.Executor holds no state
// between runs, so one is made per run.
type profileCodex struct {
	db       *sql.DB
	home     string // the owner's home: ~/.codex when the profile has none
	unjudged func(executor.Request, executor.ActionRequest)
	effort   string
	logf     func(format string, args ...any)
}

func (p *profileCodex) ID() executor.ID { return codexapp.ID }

func (p *profileCodex) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	bin, codexHome, err := cliOf(ctx, p.db, codexapp.ID, req.Run)
	if err != nil {
		return executor.Result{}, err
	}
	if codexHome == "" {
		codexHome = filepath.Join(p.home, ".codex")
	}
	e := &codexapp.Executor{Bin: bin, CodexHome: codexHome,
		Unjudged: p.unjudged, Effort: p.effort, Logf: p.logf}
	req.Skills = runSkills(ctx, p.db, codexapp.ID, req, p.logf)
	return e.Run(ctx, req, cb)
}

// Ask is codexapp.Executor.Ask with the CLI and CODEX_HOME of run.
func (p *profileCodex) Ask(ctx context.Context, run int64, env executor.Env, dir, prompt, model, effort string) (executor.Answer, error) {
	bin, codexHome, err := cliOf(ctx, p.db, codexapp.ID, run)
	if err != nil {
		return executor.Answer{}, err
	}
	if codexHome == "" {
		codexHome = filepath.Join(p.home, ".codex")
	}
	return (&codexapp.Executor{Bin: bin, CodexHome: codexHome, Logf: p.logf}).Ask(ctx, env, dir, prompt, model, effort)
}

// profileClaude is the Claude Code executor of the registry: each run uses
// the claude CLI of its profile. claude.Executor holds no state between
// runs, so one is made per run.
type profileClaude struct {
	db   *sql.DB
	logf func(format string, args ...any)
}

func (p *profileClaude) ID() executor.ID { return claude.ID }

func (p *profileClaude) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	bin, _, err := cliOf(ctx, p.db, claude.ID, req.Run)
	if err != nil {
		return executor.Result{}, err
	}
	req.Skills = runSkills(ctx, p.db, claude.ID, req, p.logf)
	return (&claude.Executor{Bin: bin, Logf: p.logf}).Run(ctx, req, cb)
}

// Ask is claude.Ask with the CLI of run.
func (p *profileClaude) Ask(ctx context.Context, run int64, env executor.Env, dir, prompt, model, effort string) (executor.Answer, error) {
	bin, _, err := cliOf(ctx, p.db, claude.ID, run)
	if err != nil {
		return executor.Answer{}, err
	}
	return claude.Ask(ctx, bin, env, dir, prompt, model, effort)
}

// toolModels lists the models Claude Code or Codex says the owner's account
// can use, with the CLI an AI team dispatch would use and the environment
// of the moment (setup.Config.Models).
func (c *codexThreads) toolModels(ctx context.Context, tool string) ([]executor.Model, error) {
	bin, home, err := cliOf(ctx, c.db, executor.ID(tool), team.RunBase)
	if err != nil {
		return nil, err
	}
	env := c.env(ctx)
	switch executor.ID(tool) {
	case claude.ID:
		return claude.Models(ctx, bin, executor.Request{Env: env}.ClaudeEnv(), c.dir)
	case codexapp.ID:
		if home == "" {
			home = filepath.Join(c.home, ".codex")
		}
		return (&idesessions.AppServer{Bin: bin, CodexHome: home, Dir: c.dir, Env: env}).Models(ctx)
	}
	return nil, fmt.Errorf("app: no model list for %s", tool)
}

// codexThreads is idesessions.Codex over the Codex CLI of the newest Codex
// profile, with the login shell's environment of the moment.
type codexThreads struct {
	db       *sql.DB
	home     string
	user     string
	tmp      string
	dir      string // <app data>/ide-import
	settings func() setup.Settings
	proxy    func(context.Context) netproxy.Settings // nil: none
}

func (c *codexThreads) server(ctx context.Context) (*idesessions.AppServer, error) {
	var bin, home string
	err := c.db.QueryRowContext(ctx, `SELECT cli_path, home_dir FROM executor_profile WHERE executor = 'codex'
		ORDER BY (git_run_check = 'passed' OR plain_run_check = 'passed') DESC, id DESC LIMIT 1`).Scan(&bin, &home)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errors.New("app: Codex is not set up")
	}
	if err != nil {
		return nil, err
	}
	if home == "" {
		home = filepath.Join(c.home, ".codex")
	}
	return &idesessions.AppServer{Bin: bin, CodexHome: home, Dir: c.dir, Env: c.env(ctx)}, nil
}

func (c *codexThreads) env(ctx context.Context) executor.Env {
	st := c.settings()
	env := executor.Env{Path: st.LoginPath, Home: c.home, User: c.user, TmpDir: c.tmp, Lang: st.Lang}
	if c.proxy != nil {
		env.Proxy = c.proxy(ctx)
	}
	return env
}

func (c *codexThreads) List(ctx context.Context, cwds []string) ([]idesessions.Thread, error) {
	a, err := c.server(ctx)
	if err != nil {
		return nil, err
	}
	return a.List(ctx, cwds)
}

func (c *codexThreads) Fork(ctx context.Context, id, cwd string) (string, error) {
	a, err := c.server(ctx)
	if err != nil {
		return "", err
	}
	return a.Fork(ctx, id, cwd)
}

func (c *codexThreads) Delete(ctx context.Context, id string) error {
	a, err := c.server(ctx)
	if err != nil {
		return err
	}
	return a.Delete(ctx, id)
}

func (c *codexThreads) Turns(ctx context.Context, id string, n int) ([]idesessions.Turn, error) {
	a, err := c.server(ctx)
	if err != nil {
		return nil, err
	}
	return a.Turns(ctx, id, n)
}

// findGit returns the git for AgentRelay's own calls the way the setup page
// detects it (design 第 4 步, never starting /usr/bin/git without the
// command line developer tools, whose shim opens an install dialog):
// /usr/bin/git when `xcode-select -p` names a developer directory,
// otherwise a git in the recorded login PATH outside /usr/bin. With none
// it is /usr/bin/git, which only runs for git workspaces (added only when
// git was there) and which the dependency check reports when it is gone.
func findGit(loginPath string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
	if out, err := cmd.Output(); err == nil && strings.TrimSpace(string(out)) != "" {
		return "/usr/bin/git"
	}
	for _, dir := range filepath.SplitList(loginPath) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, "git")
		real, err := filepath.EvalSymlinks(p)
		if err != nil || filepath.Dir(real) == "/usr/bin" {
			continue
		}
		if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return "/usr/bin/git"
}
