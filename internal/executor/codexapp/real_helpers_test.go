//go:build codexreal

package codexapp

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// Real runs use the installed codex-cli:
//
//	go test -tags codexreal -run TestReal -v ./internal/executor/codexapp/
//
// AGENTRELAY_CODEX_BIN overrides /opt/homebrew/bin/codex.
// AGENTRELAY_CODEX_RECORD=1 sanitizes the recorded exchanges into testdata.

func realBin(t *testing.T) string {
	if b := os.Getenv("AGENTRELAY_CODEX_BIN"); b != "" {
		return b
	}
	return "/opt/homebrew/bin/codex"
}

func run1(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(args[0], args[1:]...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=probe", "GIT_AUTHOR_EMAIL=probe@example.invalid",
		"GIT_COMMITTER_NAME=probe", "GIT_COMMITTER_EMAIL=probe@example.invalid")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func write(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// realEnv is a synthetic task in a temporary root: for git a repository
// with a bare remote and the task worktree on ar/<n>/probe, for plain a
// folder copy; both a Go module.
type realEnv struct {
	root, copy, data, gitDir, repo, remote, tmp, home, inbox, objects, workspace string
	kind                                                                         executor.WorkspaceKind
	task                                                                         int64
}

func newRealEnv(t *testing.T, kind executor.WorkspaceKind, task int64, repoName string) *realEnv {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	n := strconv.FormatInt(task, 10)
	e := &realEnv{root: root, kind: kind, task: task, data: filepath.Join(root, "data"), tmp: filepath.Join(root, "T"), home: home}
	e.inbox = filepath.Join(e.data, "inbox", n)
	for _, d := range []string{e.tmp, e.inbox, executor.CacheDir(e.data)} {
		os.MkdirAll(d, 0o700)
	}
	write(t, filepath.Join(e.inbox, "note.txt"), "synthetic inbox file\n")
	if _, err := executor.WriteGitConfig(e.data, home); err != nil {
		t.Fatal(err)
	}
	module := "module example.com/probe\n\ngo 1.22\n"
	add := "package probe\n\nfunc Add(a, b int) int { return a + b }\n"
	if kind == executor.WorkspaceGit {
		e.repo = filepath.Join(root, repoName)
		e.workspace = e.repo
		e.gitDir = filepath.Join(e.repo, ".git")
		e.remote = filepath.Join(root, "remote.git")
		run1(t, root, "git", "init", "-q", "-b", "main", e.repo)
		write(t, filepath.Join(e.repo, "go.mod"), module)
		write(t, filepath.Join(e.repo, "add.go"), add)
		run1(t, e.repo, "git", "add", "-A")
		run1(t, e.repo, "git", "commit", "-q", "-m", "init")
		run1(t, e.repo, "git", "branch", "ar-probe-old")
		run1(t, root, "git", "init", "-q", "--bare", e.remote)
		run1(t, e.repo, "git", "remote", "add", "origin", e.remote)
		run1(t, e.repo, "git", "push", "-q", "origin", "main")
		e.copy = filepath.Join(e.data, "worktrees", n)
		run1(t, e.repo, "git", "worktree", "add", "-q", "-b", "ar/"+n+"/probe", e.copy, "main")
		e.objects = filepath.Join(e.data, "objects", n)
		write(t, filepath.Join(e.objects, "info", "alternates"), filepath.Join(e.gitDir, "objects")+"\n")
	} else {
		e.workspace = filepath.Join(root, "folder")
		write(t, filepath.Join(e.workspace, "go.mod"), module)
		write(t, filepath.Join(e.workspace, "add.go"), add)
		e.copy = filepath.Join(e.data, "copies", n, "files")
		write(t, filepath.Join(e.copy, "go.mod"), module)
		write(t, filepath.Join(e.copy, "add.go"), add)
	}
	return e
}

func (e *realEnv) request(prompt, session string) executor.Request {
	return executor.Request{
		Task: e.task, Run: 1, CopyPath: e.copy, Kind: e.kind, Inbox: e.inbox, SessionID: session, Prompt: prompt,
		Env: executor.Env{Path: "/opt/homebrew/bin:/usr/local/bin:/usr/bin:/bin:/usr/sbin:/sbin", Home: e.home,
			User: os.Getenv("USER"), TmpDir: e.tmp, DataDir: e.data, ObjectDir: e.objects},
	}
}

func (e *realEnv) layout(codexHome string) recLayout {
	return recLayout{Root: e.root, Copy: e.copy, Data: e.data, GitDir: e.gitDir, Tmp: e.tmp, Home: e.home, CodexHome: codexHome}
}

func (e *realEnv) policy(t *testing.T) *policy.Policy {
	env := policy.Env{Home: e.home, AppDataDir: e.data, TempDir: e.tmp, CacheDir: executor.CacheDir(e.data),
		Workspace: e.workspace, Copy: e.copy, Inbox: e.inbox}
	if e.kind == executor.WorkspaceGit {
		env.WorkspaceKind, env.DefaultBranch, env.Objects = policy.WorkspaceGit, "main", e.objects
	} else {
		env.WorkspaceKind = policy.WorkspacePlain
	}
	p, err := policy.New(env)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// record keeps a raw recording, and with AGENTRELAY_CODEX_RECORD=1 writes
// its sanitized fixture.
func record(t *testing.T, name string, lay recLayout, raw []byte) {
	t.Helper()
	if dir := os.Getenv("AGENTRELAY_CODEX_RAW_DIR"); dir != "" {
		lb, _ := json.Marshal(lay)
		os.WriteFile(filepath.Join(dir, name+".log"), raw, 0o600)
		os.WriteFile(filepath.Join(dir, name+".layout.json"), lb, 0o600)
	}
	out, err := sanitize(raw, lay, nil)
	if err != nil {
		t.Fatalf("sanitize %s: %v", name, err)
	}
	host, _ := os.Hostname()
	out = append([]byte("# "+name+": recorded from codex-cli 0.174.0 by the real-run test, sanitized\n"), out...)
	if err := checkPrivate(name, out, lay.Home, host, filepath.Base(lay.Home)); err != nil {
		t.Fatal(err)
	}
	if os.Getenv("AGENTRELAY_CODEX_RECORD") == "1" {
		if err := os.WriteFile(filepath.Join("testdata", name+".jsonl"), out, 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote testdata/%s.jsonl", name)
	}
}

// realJudge stands in for the scheduler: policy grades every action, the
// owner approves the first "ask first" of the round after a pause, and the
// round grant lets the later ones through. Pushes are done by the test
// (standing in for PushProxy) and declined with the result as message.
type realJudge struct {
	t      *testing.T
	pol    *policy.Policy
	push   func() string // performs the push, returns the result text
	pause  time.Duration
	mu     sync.Mutex
	grant  bool
	log    []string
	asks   int
	byHand int
}

func (j *realJudge) judge(ctx context.Context, ar executor.ActionRequest) executor.Judgement {
	d := j.pol.Decide(ar.Action)
	j.mu.Lock()
	granted := j.grant
	j.mu.Unlock()
	verdict := executor.Judgement{Verdict: executor.Accept}
	how := "allow"
	switch d.Level {
	case policy.Deny:
		verdict = executor.Judgement{Verdict: executor.Decline, Message: "这一步不能做：" + policy.RuleTitle(d.Rule) + "。不要换写法绕过，继续其余工作，并在结果里说明"}
		how = "deny"
	case policy.Ask:
		j.mu.Lock()
		j.asks++
		j.mu.Unlock()
		how = "round grant"
		if !granted {
			how = "owner approved"
			select {
			case <-time.After(j.pause):
			case <-ctx.Done():
				return executor.Judgement{Verdict: executor.Cancel}
			}
			j.mu.Lock()
			j.grant = true
			j.byHand++
			j.mu.Unlock()
		}
		if d.Proxy {
			verdict = executor.Judgement{Verdict: executor.Decline, Message: "AgentRelay 已代为执行：" + j.push() + "。不要自己再执行这一步，继续其余工作"}
			how += ", pushed by AgentRelay"
		}
	}
	j.mu.Lock()
	j.log = append(j.log, d.Level.String()+" "+d.Rule+" ("+d.Target+") -> "+string(verdict.Verdict)+" ["+how+"]")
	j.mu.Unlock()
	return verdict
}

// cleanupThreads deletes every thread whose cwd is one of dirs and checks
// that thread/list then returns none.
func cleanupThreads(t *testing.T, bin string, cwd string, dirs []string) {
	t.Helper()
	home, _ := os.UserHomeDir()
	cmd := exec.Command(bin, "app-server", "--listen", "stdio://")
	cmd.Dir = cwd
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=" + home, "USER=" + os.Getenv("USER"), "TMPDIR=" + os.TempDir(),
		"LANG=en_US.UTF-8", "CODEX_HOME=" + filepath.Join(home, ".codex")}
	in, _ := cmd.StdinPipe()
	outR, outW, _ := os.Pipe()
	cmd.Stdout = outW
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	outW.Close()
	c := newConn(in, nil)
	go c.read(outR)
	defer func() {
		in.Close()
		done := make(chan struct{})
		go func() { cmd.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			cmd.Process.Kill()
			<-done
		}
	}()
	ctx := context.Background()
	if _, err := c.call(ctx, "initialize", map[string]any{"clientInfo": map[string]any{"name": "agentrelay-test", "title": nil, "version": "1"},
		"capabilities": map[string]any{"experimentalApi": false, "requestAttestation": false}}, time.Minute); err != nil {
		t.Fatal(err)
	}
	c.notify("initialized")
	kinds := []string{"cli", "vscode", "exec", "appServer", "subAgent", "subAgentReview", "subAgentCompact", "subAgentThreadSpawn", "subAgentOther", "unknown"}
	list := func() []string {
		raw, err := c.call(ctx, "thread/list", map[string]any{"cwd": dirs, "limit": 100, "sourceKinds": kinds}, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		var r struct {
			Data []struct {
				ID string `json:"id"`
			} `json:"data"`
		}
		json.Unmarshal(raw, &r)
		var ids []string
		for _, d := range r.Data {
			ids = append(ids, d.ID)
		}
		return ids
	}
	ids := list()
	for _, id := range ids {
		if _, err := c.call(ctx, "thread/delete", map[string]any{"threadId": id}, time.Minute); err != nil {
			t.Errorf("thread/delete: %v", err)
		}
	}
	left := list()
	t.Logf("threads under the synthetic directories: %d deleted, %d left", len(ids), len(left))
	if len(left) != 0 {
		t.Errorf("%d threads left", len(left))
	}
}

func readTap(b *bytes.Buffer) []byte { return append([]byte(nil), b.Bytes()...) }
