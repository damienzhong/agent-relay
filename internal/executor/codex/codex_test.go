package codex

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

// fakeCodex writes a script that prints `codex-cli <version>` for --version
// and otherwise runs body. It is reached through a symlink, like Homebrew's.
func fakeCodex(t *testing.T, version, body string) string {
	t.Helper()
	dir := t.TempDir()
	real := filepath.Join(dir, "Caskroom", "codex", version, "bin", "codex")
	os.MkdirAll(filepath.Dir(real), 0o700)
	script := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo codex-cli " + version + "; exit 0; fi\n" + body
	if err := os.WriteFile(real, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "codex")
	if err := os.Symlink(real, link); err != nil {
		t.Fatal(err)
	}
	return link
}

func run(t *testing.T, e *Executor, ctx context.Context) executor.Result {
	t.Helper()
	res, err := e.Run(ctx, executor.Request{Task: 1, Worktree: t.TempDir(), Prompt: "read"}, executor.Callbacks{})
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestRunSuccess(t *testing.T) {
	bin := fakeCodex(t, "0.174.0", `cat >/dev/null
echo '{"type":"thread.started","thread_id":"x"}'
echo 'not json'
echo '{"type":"item.started","item":{"type":"command_execution","command":"cat a"}}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"first"}}'
echo '{"type":"item.completed","item":{"type":"agent_message","text":"答案"}}'
echo '{"type":"turn.completed","usage":{}}'
`)
	res := run(t, &Executor{Bin: bin, CodexHome: t.TempDir()}, context.Background())
	if res.Outcome != executor.Succeeded || res.Conclusion != "答案" {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunUnauthorized(t *testing.T) {
	bin := fakeCodex(t, "0.174.0", `cat >/dev/null
echo '{"type":"turn.failed","error":{"message":"unexpected status 401 Unauthorized"}}'
exit 1
`)
	res := run(t, &Executor{Bin: bin, CodexHome: t.TempDir()}, context.Background())
	if res.Outcome != executor.Failed || !strings.Contains(res.Conclusion, "未登录") {
		t.Fatalf("result = %+v", res)
	}
}

func TestRunRejectsUnverifiedVersion(t *testing.T) {
	bin := fakeCodex(t, "0.149.0", "exit 0\n")
	_, err := (&Executor{Bin: bin, CodexHome: t.TempDir()}).Run(context.Background(),
		executor.Request{Worktree: t.TempDir()}, executor.Callbacks{})
	if err == nil || !strings.Contains(err.Error(), "0.149.0") {
		t.Fatalf("err = %v", err)
	}
}

// The fake starts a child in its own process group, as Codex does for tool
// commands, then blocks. Cancelling must stop codex and reap that child.
func TestCancelReapsDetachedChildren(t *testing.T) {
	// Unique to this test process: other checkouts may run this test at the
	// same time.
	marker := "agentrelay-test-" + strconv.Itoa(os.Getpid()) + "-" + strings.ReplaceAll(t.Name(), "/", "-")
	bin := fakeCodex(t, "0.174.0", `cat >/dev/null
/usr/bin/perl -e 'setpgrp(0,0); exec {"/bin/sleep"} "`+marker+`", "300"' &
echo '{"type":"item.started","item":{"type":"command_execution","command":"sleep"}}'
trap 'exit 130' INT
while :; do sleep 0.1; done
`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(1500 * time.Millisecond); cancel() }()
	start := time.Now()
	res := run(t, &Executor{Bin: bin, CodexHome: t.TempDir()}, ctx)
	if res.Outcome != executor.Cancelled {
		t.Fatalf("result = %+v", res)
	}
	if d := time.Since(start); d > 10*time.Second {
		t.Errorf("cancel took %s", d)
	}
	out, _ := exec.Command("/usr/bin/pgrep", "-f", marker).Output()
	if s := strings.TrimSpace(string(out)); s != "" {
		exec.Command("/usr/bin/pkill", "-f", marker).Run()
		t.Fatalf("detached child left running: %s", s)
	}
}

func TestArgsKeepPromptOut(t *testing.T) {
	args := Args("/opt/homebrew/Caskroom/codex/0.174.0/bin/codex", "/v/view")
	joined := strings.Join(args, " ")
	for _, want := range []string{`"/opt/homebrew/Caskroom/codex/0.174.0"="read"`, `"/v/view"="read"`, "--cd /v/view",
		"features.multi_agent=false", "allow_login_shell=false", "network.enabled=false"} {
		if !strings.Contains(joined, want) {
			t.Errorf("args missing %q", want)
		}
	}
	if args[len(args)-1] != "-" {
		t.Errorf("prompt must come from stdin, last arg = %q", args[len(args)-1])
	}
}

func TestReadLineSkipsOversized(t *testing.T) {
	long := strings.Repeat("x", 300)
	st := parse(strings.NewReader(`{"type":"item.completed","item":{"type":"agent_message","text":"`+long+`"}}`+"\n"+
		`{"type":"turn.completed"}`+"\n"), func(executor.Step) {})
	if !st.completed || st.last != long {
		t.Fatalf("state = %+v", st)
	}
}
