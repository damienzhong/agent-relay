package codexapp

import (
	"errors"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// config/read that differs from the overrides stops the run before any
// thread: one case per checked key.
func TestConfigMismatchRefuses(t *testing.T) {
	cases := map[string]func(cfg map[string]any){
		"hooks on":            func(c map[string]any) { obj(c, "features")["hooks"] = true },
		"feature missing":     func(c map[string]any) { delete(obj(c, "features"), "memories") },
		"login shell":         func(c map[string]any) { c["allow_login_shell"] = true },
		"web search":          func(c map[string]any) { c["web_search"] = "live" },
		"other profile":       func(c map[string]any) { c["default_permissions"] = ":workspace" },
		"extra write":         func(c map[string]any) { obj(c, "permissions", "agentrelay", "filesystem")["/"] = "write" },
		"entry missing":       func(c map[string]any) { delete(obj(c, "permissions", "agentrelay", "filesystem"), ":minimal") },
		"network off":         func(c map[string]any) { obj(c, "permissions", "agentrelay", "network")["enabled"] = false },
		"bad mcp_servers":     func(c map[string]any) { c["mcp_servers"] = "oops" },
		"mcp entry not table": func(c map[string]any) { obj(c, "mcp_servers")["mcp-9"] = 1 },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, executor.WorkspaceGit)
			h.e.setMCP([]string{"mcp-1", "mcp-2", "mcp-9"})
			cfg := edit(t, h.configResult(), func(m map[string]any) { change(obj(m, "config")) })
			h.start("")
			p := h.f.next()
			p.reply(p.expect("initialize"), string(h.basic.result(t, "initialize", 0)))
			p.expect("initialized")
			p.reply(p.expect("config/read"), cfg)
			p.waitEOF()
			r := h.wait()
			if r.err != nil || r.res.Outcome != executor.Failed || r.res.NeedsOwner != executor.ConfigCheckFailed || r.res.ErrorCode != CodeConfig {
				t.Fatalf("result %+v %v", r.res, r.err)
			}
			if len(h.started) != 0 {
				t.Error("Started was called")
			}
			h.f.none(200 * time.Millisecond)
		})
	}
}

// The recorded MCP restart: the first process shows MCP servers that are
// on; the executor restarts with each of them turned off and goes on.
func TestMCPRestart(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "config-restart", h.vars)
	h.start("")
	p1 := h.f.next()
	if strings.Contains(strings.Join(p1.overrides(), " "), "mcp_servers") {
		t.Errorf("first start already turns off %q", p1.overrides())
	}
	h.replayLines(p1, linesOf(fx, 1)[:5]) // initialize, initialized, config/read
	p1.waitEOF()
	p2 := h.f.next()
	o := strings.Join(p2.overrides(), " ")
	for _, n := range []string{"mcp-1", "mcp-2"} {
		if !strings.Contains(o, "mcp_servers."+n+".enabled=false") {
			t.Errorf("restart lacks %s: %s", n, o)
		}
	}
	h.replayLines(p2, linesOf(fx, 2)[:5])
	p2.reply(p2.expect("account/read"), string(h.basic.result(t, "account/read", 0)))
	p2.reply(p2.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
	p2.reply(p2.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
	finish(t, h, p2)
	if len(h.started) != 1 || h.started[0] != p2.hello.Pid {
		t.Errorf("Started %v, want the second process %d", h.started, p2.hello.Pid)
	}
	if got := strings.Join(h.e.knownMCP(), ","); got != "mcp-1,mcp-2" {
		t.Errorf("known %q", got)
	}
}

// A cached name that is no longer configured stops app-server (recorded:
// "invalid transport"); the executor retries without names.
func TestStaleMCPName(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "config-stale", h.vars)
	h.e.setMCP([]string{"gone", "mcp-1", "mcp-2"})
	h.start("")
	p1 := h.f.next()
	if !strings.Contains(strings.Join(p1.overrides(), " "), "mcp_servers.gone.enabled=false") {
		t.Errorf("first start %q", p1.overrides())
	}
	p1.expect("initialize")
	p1.control("exit 1") // app-server exits before answering
	p2 := h.f.next()
	if strings.Contains(strings.Join(p2.overrides(), " "), "mcp_servers") {
		t.Errorf("retry still has names: %q", p2.overrides())
	}
	h.replayLines(p2, linesOf(fx, 2)[:5])
	p2.waitEOF()
	p3 := h.f.next()
	h.replayLines(p3, linesOf(fx, 3)[:5])
	p3.reply(p3.expect("account/read"), string(h.basic.result(t, "account/read", 0)))
	p3.reply(p3.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
	p3.reply(p3.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
	finish(t, h, p3)
}

// Without a cached name a failed start is not retried.
func TestStartFailure(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	p.expect("initialize")
	p.control("exit 1")
	r := h.wait()
	if r.err != nil || r.res.NeedsOwner != executor.ConfigCheckFailed || r.res.ErrorCode != CodeStart {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	h.f.none(200 * time.Millisecond)
}

func linesOf(fx *fixture, process int) []fxLine {
	var out []fxLine
	for _, l := range fx.lines {
		if l.process == process {
			out = append(out, l)
		}
	}
	return out
}

// A trusted repository's worktree loads the copy's .codex/ (recorded: a
// project layer without disabledReason), so the baseline check decides.
func TestProjectConfigNeedsBaseline(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		env := newTestEnvN(t, executor.WorkspaceGit, 2, "repo-trusted")
		h := newHarnessEnv(t, env)
		cfg := string(loadFixture(t, "config-trusted", h.vars).result(t, "config/read", 0))
		if mismatch {
			h.dirErr = errors.New(".codex/hooks.json is new")
		}
		h.start("")
		p := h.f.next()
		h.opening(p, cfg)
		if mismatch {
			p.waitEOF()
			r := h.wait()
			if r.err != nil || r.res.Outcome != executor.Failed || r.res.ErrorCode != CodeCodexDir || r.res.NeedsOwner != "" {
				t.Fatalf("result %+v %v", r.res, r.err)
			}
		} else {
			p.reply(p.expect("thread/start"), edit(t, string(h.basic.result(t, "thread/start", 0)), func(m map[string]any) {
				obj(m, "sandbox")["writableRoots"] = []string{env.tmp, env.data + "/cache", env.data + "/objects/2",
					env.gitDir + "/logs/refs/heads/ar/2", env.gitDir + "/refs/heads/ar/2", env.gitDir + "/worktrees/2"}
			}))
			p.reply(p.expect("turn/start"), string(h.basic.result(t, "turn/start", 0)))
			finish(t, h, p)
		}
		if h.dirCalls != 1 {
			t.Errorf("CheckCodexDir called %d times", h.dirCalls)
		}
	}
}

// Without a baseline check a loaded project configuration stops the run.
func TestProjectConfigWithoutCheck(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.e.CheckCodexDir = nil
	h.start("")
	p := h.f.next()
	h.opening(p, h.configResult()) // no project layer: cannot be ruled out
	p.waitEOF()
	if r := h.wait(); r.res.ErrorCode != CodeCodexDir {
		t.Fatalf("result %+v", r.res)
	}
}

// The thread's sandbox must be the one the profile gives.
func TestSandboxMismatchRefuses(t *testing.T) {
	cases := map[string]func(m map[string]any){
		"extra root": func(m map[string]any) {
			obj(m, "sandbox")["writableRoots"] = append(obj(m, "sandbox")["writableRoots"].([]any), "/")
		},
		"root missing": func(m map[string]any) { obj(m, "sandbox")["writableRoots"] = []any{} },
		"full access":  func(m map[string]any) { m["sandbox"] = map[string]any{"type": "dangerFullAccess"} },
		"no network":   func(m map[string]any) { obj(m, "sandbox")["networkAccess"] = false },
		"profile":      func(m map[string]any) { m["activePermissionProfile"] = map[string]any{"id": ":workspace"} },
		"approvals":    func(m map[string]any) { m["approvalPolicy"] = "never" },
		"reviewer":     func(m map[string]any) { m["approvalsReviewer"] = "auto_review" },
		"cwd":          func(m map[string]any) { m["cwd"] = "/elsewhere" },
	}
	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t, executor.WorkspaceGit)
			h.start("")
			p := h.f.next()
			h.opening(p, h.configResult())
			p.reply(p.expect("thread/start"), edit(t, string(h.basic.result(t, "thread/start", 0)), change))
			del := p.expect("thread/delete")
			if !strings.Contains(string(del.Params), "00000000-0000-0000-0000-000000000001") {
				t.Errorf("thread/delete %s", del.Params)
			}
			p.reply(del, "{}")
			p.waitEOF()
			r := h.wait()
			if r.err != nil || r.res.Outcome != executor.Failed || r.res.NeedsOwner != executor.ConfigCheckFailed || r.res.ErrorCode != CodeSandbox {
				t.Fatalf("result %+v %v", r.res, r.err)
			}
		})
	}
}

// The recorded plain-folder session: untrusted .codex/ is not loaded, the
// profile has no git entries.
func TestPlainCopy(t *testing.T) {
	h := newHarness(t, executor.WorkspacePlain)
	cfg := string(loadFixture(t, "config-plain-untrusted", h.vars).result(t, "config/read", 0))
	real := loadFixture(t, "real-plain", h.vars)
	h.start("")
	p := h.f.next()
	h.opening(p, cfg)
	p.reply(p.expect("thread/start"), string(real.result(t, "thread/start", 0)))
	p.reply(p.expect("turn/start"), string(real.result(t, "turn/start", 0)))
	for _, l := range real.server("turn/completed") {
		p.send(l.raw)
	}
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Succeeded {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	if h.dirCalls != 0 {
		t.Errorf("CheckCodexDir called for an untrusted folder")
	}
	if o := strings.Join(p.overrides(), " "); strings.Contains(o, "refs/heads") || strings.Contains(o, "objects") {
		t.Errorf("plain profile has git entries: %s", o)
	}
}
