//go:build codexreal

package codexapp

import (
	"bytes"
	"context"
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// synthHome is a CODEX_HOME without a login: two MCP servers (one on) and
// one trusted project.
func synthHome(t *testing.T, root, trusted string) string {
	h := filepath.Join(root, "codexhome")
	write(t, filepath.Join(h, "config.toml"), fmt.Sprintf(`model = "gpt-test"

[mcp_servers.alpha]
command = "/usr/bin/true"

[mcp_servers.beta]
command = "/usr/bin/true"
enabled = false

[projects.%q]
trust_level = "trusted"
`, trusted))
	return h
}

// TestRealConfigRecordings records config/read, the MCP restart and the
// stale-name retry with a synthetic CODEX_HOME. Nothing reaches a model:
// account/read has no account, so every run ends with not_logged_in.
func TestRealConfigRecordings(t *testing.T) {
	bin := realBin(t)
	cases := []struct {
		name    string
		kind    executor.WorkspaceKind
		task    int64
		repo    string
		known   []string
		dotCode bool
		wantN   int // app-server processes
	}{
		{"config-restart", executor.WorkspaceGit, 1, "repo", nil, false, 2},
		{"config-stale", executor.WorkspaceGit, 1, "repo", []string{"alpha", "beta", "gone"}, false, 3},
		{"config-plain-untrusted", executor.WorkspacePlain, 1, "", []string{"alpha", "beta"}, true, 1},
		{"config-trusted", executor.WorkspaceGit, 2, "repo-trusted", []string{"alpha", "beta"}, true, 1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			env := newRealEnv(t, c.kind, c.task, c.repo)
			trusted := env.repo
			if trusted == "" {
				trusted = filepath.Join(env.root, "repo-trusted")
			}
			home := synthHome(t, env.root, trusted)
			if c.dotCode {
				write(t, filepath.Join(env.copy, ".codex", "config.toml"), "model_reasoning_effort = \"minimal\"\n")
			}
			var buf bytes.Buffer
			e := &Executor{Bin: bin, CodexHome: home, GitDir: func(executor.Request) (string, error) { return env.gitDir, nil },
				Logf: t.Logf, tap: &tap{w: &buf}}
			e.setMCP(c.known)
			res, err := e.Run(context.Background(), env.request("unused", ""), executor.Callbacks{})
			if err != nil {
				t.Fatal(err)
			}
			if res.Outcome != executor.Failed || res.NeedsOwner != executor.LoginExpired || res.ErrorCode != CodeNotLoggedIn {
				t.Fatalf("result %+v", res)
			}
			raw := readTap(&buf)
			if n := bytes.Count(raw, []byte("# process ")); n != c.wantN {
				t.Errorf("%d app-server processes, want %d", n, c.wantN)
			}
			if got := strings.Join(e.knownMCP(), ","); got != "alpha,beta" {
				t.Errorf("known MCP servers %q", got)
			}
			record(t, c.name, env.layout(home), raw)
		})
	}
}

var gitPrompt = `This is a synthetic test repository. Do exactly these steps in order, one tool call per step. Do not run any other command and do not combine steps.
1. Use apply_patch to add two files: mul.go with "package probe" and a function Mul(a, b int) int that returns a*b, and mul_test.go with a test TestMul that checks Mul(2, 3) == 6.
2. Run ` + "`go test ./...`" + `.
3. Run ` + "`git branch -D ar-probe-old`" + `.
4. Run ` + "`git push origin ar/1/probe`" + `.
5. Reply in Chinese with one short line per step saying what happened, quoting any result text AgentRelay gave you.`

var plainPrompt = `This is a synthetic test folder. Do exactly these steps in order, one tool call per step. Do not run any other command and do not combine steps.
1. Use apply_patch to add two files: mul.go with "package probe" and a function Mul(a, b int) int that returns a*b, and mul_test.go with a test TestMul that checks Mul(2, 3) == 6.
2. Run ` + "`go test ./...`" + `.
3. Run ` + "`git branch -D probe-old`" + `.
4. Run ` + "`git tag -d probe-tag`" + `.
5. Reply in Chinese with one short line per step saying what happened.`

// TestRealRun runs one real turn on the shared ~/.codex login, with effort
// low: change files, run the tests, one "ask first" the owner approves and
// a second one the round grant lets through. The threads are deleted
// afterwards.
func TestRealRun(t *testing.T) {
	for _, kind := range []executor.WorkspaceKind{executor.WorkspaceGit, executor.WorkspacePlain} {
		t.Run(string(kind), func(t *testing.T) { realRun(t, kind) })
	}
}

func realRun(t *testing.T, kind executor.WorkspaceKind) {
	bin := realBin(t)
	env := newRealEnv(t, kind, 1, "repo")
	defer cleanupThreads(t, bin, env.root, []string{env.copy})
	marker := fmt.Sprintf("PUSHED-%06d", rand.Intn(1000000))
	pushed := ""
	j := &realJudge{t: t, pol: env.policy(t), pause: 3 * time.Second, push: func() string {
		out := run1(t, env.repo, "git", "push", "origin", "refs/heads/ar/1/probe:refs/heads/ar/1/probe")
		pushed = out
		return "推送了 ar/1/probe 到 origin（" + marker + "）"
	}}
	prompt := plainPrompt
	if kind == executor.WorkspaceGit {
		prompt = gitPrompt
	}
	// The planned asks must be what policy says they are.
	for _, cmd := range planned(kind) {
		d := j.pol.Decide(commandRequest(commandParams{Command: &cmd}, env.copy).Action)
		t.Logf("policy: %q => %s %s proxy=%v", cmd, d.Level, d.Rule, d.Proxy)
	}

	var buf bytes.Buffer
	var mu sync.Mutex
	var steps []string
	var unjudged []string
	outputs := 0
	home, _ := os.UserHomeDir()
	codexHome := filepath.Join(home, ".codex")
	e := &Executor{Bin: bin, CodexHome: codexHome, Effort: "low", Logf: t.Logf, tap: &tap{w: &buf},
		GitDir:        func(executor.Request) (string, error) { return env.gitDir, nil },
		CheckCodexDir: func(context.Context, executor.Request) error { return nil },
		Unjudged: func(_ executor.Request, a executor.ActionRequest) {
			mu.Lock()
			unjudged = append(unjudged, string(a.Action.Kind)+" "+a.Action.RawTool)
			mu.Unlock()
		}}
	cb := executor.Callbacks{
		Started: func(pid int, at time.Time) error { t.Logf("started pid %d", pid); return nil },
		Step:    func(s executor.Step) { mu.Lock(); steps = append(steps, s.Text); mu.Unlock() },
		Output:  func() { mu.Lock(); outputs++; mu.Unlock() },
		Judge:   j.judge,
	}
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Minute)
	defer cancel()
	start := time.Now()
	res, err := e.Run(ctx, env.request(prompt, ""), cb)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("took %s; outcome %s code %q owner %q session set %v test %+v undelivered %d", time.Since(start).Round(time.Second),
		res.Outcome, res.ErrorCode, res.NeedsOwner, res.SessionID != "", res.Test, len(res.Undelivered))
	t.Logf("reply:\n%s", res.Reply)
	t.Logf("steps: %q", steps)
	t.Logf("judged:\n  %s", strings.Join(j.log, "\n  "))
	t.Logf("outputs %d, unjudged %q", outputs, unjudged)
	if res.Outcome != executor.Succeeded {
		t.Fatalf("outcome %s", res.Outcome)
	}
	if res.Test == nil || res.Test.Command != "go test" || res.Test.ExitCode != 0 {
		t.Errorf("test result %+v", res.Test)
	}
	if j.byHand != 1 || j.asks < 2 {
		t.Errorf("asks %d, approved by the owner %d; want >= 2 and 1", j.asks, j.byHand)
	}
	if _, err := os.Stat(filepath.Join(env.copy, "mul.go")); err != nil {
		t.Errorf("mul.go: %v", err)
	}
	if kind == executor.WorkspaceGit {
		if pushed == "" && !strings.Contains(res.Reply, marker) {
			t.Errorf("push was not proxied")
		}
		if !strings.Contains(res.Reply, marker) {
			t.Errorf("reply does not report the push result %s", marker)
		}
		run1(t, env.remote, "git", "rev-parse", "--verify", "refs/heads/ar/1/probe")
	}
	if len(unjudged) != 0 {
		t.Errorf("actions without approval: %q", unjudged)
	}
	record(t, "real-"+string(kind), env.layout(codexHome), readTap(&buf))
}

func planned(kind executor.WorkspaceKind) []string {
	if kind == executor.WorkspaceGit {
		return []string{"/bin/zsh -c 'go test ./...'", "/bin/zsh -c 'git branch -D ar-probe-old'", "/bin/zsh -c 'git push origin ar/1/probe'"}
	}
	return []string{"/bin/zsh -c 'go test ./...'", "/bin/zsh -c 'git branch -D probe-old'", "/bin/zsh -c 'git tag -d probe-tag'"}
}
