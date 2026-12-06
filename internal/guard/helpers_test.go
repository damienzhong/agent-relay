package guard_test

import (
	"agentrelay/internal/guard"
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/proc"
)

// clientEnv makes the test binary run guard.Main instead of the tests, so
// it can stand in for `agentrelay guard` in a real process chain.
const clientEnv = "AGENTRELAY_GUARDTEST_CLIENT"

func TestMain(m *testing.M) {
	if os.Getenv(clientEnv) == "1" {
		os.Exit(guard.Main(os.Stdin, os.Stderr, os.Getenv))
	}
	os.Exit(m.Run())
}

// layout is a synthetic task: home, application data directory with the
// task's copy, inbox, objects and cache, a workspace and a temp directory.
type layout struct {
	root, home, appData, copy, inbox, objects, cache, workspace, outside, tmp string
}

func newLayout(t *testing.T) layout {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	l := layout{
		root:      root,
		home:      filepath.Join(root, "home"),
		appData:   filepath.Join(root, "appdata"),
		workspace: filepath.Join(root, "ws"),
		outside:   filepath.Join(root, "outside"),
		tmp:       filepath.Join(root, "tmp"),
	}
	l.copy = filepath.Join(l.appData, "worktrees", "1")
	l.inbox = filepath.Join(l.appData, "inbox", "1")
	l.objects = filepath.Join(l.appData, "objects", "1")
	l.cache = filepath.Join(l.appData, "cache")
	for _, d := range []string{l.home, l.copy, l.inbox, l.objects, l.cache, l.workspace, l.outside, l.tmp, filepath.Join(l.home, ".ssh")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return l
}

func (l layout) policy(t *testing.T) *policy.Policy {
	t.Helper()
	p, err := policy.New(policy.Env{
		Home: l.home, AppDataDir: l.appData, TempDir: l.tmp, CacheDir: l.cache,
		WorkspaceKind: policy.WorkspaceGit, Workspace: l.workspace, DefaultBranch: "main",
		Copy: l.copy, Inbox: l.inbox, Objects: l.objects,
	})
	if err != nil {
		t.Fatal(err)
	}
	return p
}

// fixture returns a recorded hook input (testdata/hook-<name>.json) with
// the placeholders replaced by l's directories.
func (l layout) fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", "hook-"+name+".json"))
	if err != nil {
		t.Fatal(err)
	}
	return []byte(strings.NewReplacer(
		"{{COPY}}", l.copy, "{{INBOX}}", l.inbox, "{{APPDATA}}", l.appData,
		"{{OUTSIDE}}", l.outside, "{{TMP}}", l.tmp,
	).Replace(string(b)))
}

// hookInput is a synthetic PreToolUse input.
func hookInput(cwd, tool, toolInput string) []byte {
	return []byte(`{"session_id":"sess_00000000-0000-4000-8000-000000000001","hook_event_name":"PreToolUse","cwd":"` +
		cwd + `","tool_name":"` + tool + `","tool_input":` + toolInput + `}`)
}

// logBuf collects the server's log lines.
type logBuf struct {
	mu    sync.Mutex
	lines []string
}

func (b *logBuf) add(line string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lines = append(b.lines, line)
}

func (b *logBuf) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return strings.Join(b.lines, "\n")
}

// startServer listens on a socket in a fresh directory and expects peers
// to run the test binary.
func startServer(t *testing.T) (*guard.Server, *logBuf) {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "grd") // short: socket paths are limited to 104 bytes
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Remove(dir) })
	logs := &logBuf{}
	s, err := guard.Listen(filepath.Join(dir, "guard.sock"), guard.Options{Executable: exe, Log: logs.add})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s, logs
}

// self is the test process, registered as the "kiro-cli" of in-process
// hook calls: guard.Main then runs in a peer whose chain starts with it.
func self(t *testing.T) guard.Process {
	t.Helper()
	start, err := proc.StartTime(os.Getpid())
	if err != nil {
		t.Fatal(err)
	}
	return guard.Process{PID: os.Getpid(), Start: start}
}

type judgeFunc func(ctx context.Context, req executor.ActionRequest) executor.Judgement

// register registers run key "7" of task 1 and returns its env.
func register(t *testing.T, s *guard.Server, p guard.Process, judge judgeFunc) func(string) string {
	t.Helper()
	unreg, err := s.Register(guard.Run{Task: 1, Key: "7", Process: p, Judge: judge})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(unreg)
	return envOf(map[string]string{guard.EnvSocket: s.Path(), guard.EnvTask: "1", guard.EnvRun: "7"})
}

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// callHook runs guard.Main in-process.
func callHook(input []byte, getenv func(string) string) (int, string) {
	var stderr bytes.Buffer
	code := guard.Main(bytes.NewReader(input), &stderr, getenv)
	return code, strings.TrimSpace(stderr.String())
}

// shortTimeouts shortens the hook deadlines for the test.
func shortTimeouts(t *testing.T, normal, proxy time.Duration) {
	t.Helper()
	t.Cleanup(guard.SetTimeouts(normal, proxy))
}
