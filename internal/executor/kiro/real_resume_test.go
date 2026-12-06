package kiro

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/guard/guardtest"
	"agentrelay/internal/policy"
)

// TestRealKiroResumeMissing runs the real kiro-cli once with --resume-id of
// a session that does not exist (AGENTRELAY_KIRO_REAL_RESUME=1; the model
// is claude-haiku-5.5, the dedicated KIRO_HOME is in t.TempDir(), the
// shared kiro-cli login is used). It shows what a failed resume looks like
// (testdata/stream-resume-missing.jsonl was recorded from it) and checks
// that the executor reports it as ErrResumeFailed. kiro-cli runs behind a
// bash wrapper that copies its stdout and stderr into the test's temporary
// directory (and AGENTRELAY_KIRO_REAL_OUT when set) for the record.
func TestRealKiroResumeMissing(t *testing.T) {
	if os.Getenv("AGENTRELAY_KIRO_REAL_RESUME") != "1" {
		t.Skip("set AGENTRELAY_KIRO_REAL_RESUME=1 to run the real kiro-cli with a missing session")
	}
	bin := os.Getenv("AGENTRELAY_KIRO_BIN")
	if bin == "" {
		home, _ := os.UserHomeDir()
		bin = filepath.Join(home, ".local", "bin", "kiro-cli")
	}
	real, err := filepath.EvalSymlinks(bin)
	if err != nil {
		t.Fatal(err)
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	u, _ := user.Current()
	appExe := filepath.Join(root, "Agent Relay.app", "Contents", "MacOS", "agentrelay")
	if out, err := exec.Command("go", "build", "-o", appExe, "agentrelay/cmd/agentrelay").CombinedOutput(); err != nil {
		t.Fatalf("build agentrelay: %v\n%s", err, out)
	}
	appData := filepath.Join(root, "app data")
	kiroHome := filepath.Join(appData, "kiro-home")
	tmp := filepath.Join(root, "tmp")
	inbox := filepath.Join(appData, "inbox", "3")
	copyDir := filepath.Join(appData, "copies", "3", "files")
	empty := filepath.Join(root, "empty")
	for _, d := range []string{kiroHome, tmp, inbox, copyDir, executor.CacheDir(appData), empty} {
		must(t, os.MkdirAll(d, 0o700))
	}
	must(t, os.WriteFile(filepath.Join(copyDir, "notes.txt"), []byte("status: draft\n"), 0o600))
	if _, err := executor.WriteGitConfig(appData, home); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(root, "raw")
	must(t, os.MkdirAll(out, 0o700))
	wrapper := filepath.Join(root, "kiro-tee")
	script := "#!/bin/bash\nset -o pipefail\nif [ \"$1\" != chat ]; then exec '" + real + "' \"$@\"; fi\n" +
		"'" + real + "' \"$@\" 2> >(/usr/bin/tee '" + filepath.Join(out, "stderr.txt") + "' >&2) | /usr/bin/tee '" +
		filepath.Join(out, "stdout.jsonl") + "'\ncode=$?\necho \"$code\" > '" + filepath.Join(out, "exit.txt") + "'\nexit $code\n"
	must(t, os.WriteFile(wrapper, []byte(script), 0o700))

	sockDir, err := os.MkdirTemp("", "krr")
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(sockDir)
	logs := &lineLog{}
	srv, err := guard.Listen(filepath.Join(sockDir, "guard.sock"), guard.Options{Executable: appExe, Log: logs.add})
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	exe := &Executor{Bin: wrapper, KiroHome: kiroHome, Guard: srv, SteeringDir: filepath.Join(empty, "steering"),
		SkillsDir: filepath.Join(empty, "skills")}
	pol, err := policy.New(policy.Env{Home: home, AppDataDir: appData, AppBundle: filepath.Join(root, "Agent Relay.app"),
		TempDir: tmp, CacheDir: executor.CacheDir(appData), WorkspaceKind: policy.WorkspacePlain, Workspace: filepath.Join(root, "ws"),
		Copy: copyDir, Inbox: inbox, Base: filepath.Join(appData, "copies", "3", "base")})
	if err != nil {
		t.Fatal(err)
	}
	judge := &guardtest.Judge{Policy: pol}
	b := make([]byte, 16)
	rand.Read(b)
	b[6], b[8] = b[6]&0x0f|0x40, b[8]&0x3f|0x80
	h := hex.EncodeToString(b)
	missing := "sess_" + h[:8] + "-" + h[8:12] + "-" + h[12:16] + "-" + h[16:20] + "-" + h[20:]
	req := executor.Request{Task: 3, Run: 31, CopyPath: copyDir, Kind: executor.WorkspacePlain, Inbox: inbox,
		Model: "claude-haiku-5.5", SessionID: missing, Prompt: "Reply with the single word OK. Do not use any tool.",
		Env: executor.Env{Path: "/usr/bin:/bin:/usr/sbin:/sbin", Home: home, User: u.Username, TmpDir: tmp, DataDir: appData}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	start := time.Now()
	rep, err := exe.RunReport(ctx, req, executor.Callbacks{Judge: judge.Judge})
	if err != nil {
		t.Fatal(err)
	}
	stdout, _ := os.ReadFile(filepath.Join(out, "stdout.jsonl"))
	stderr, _ := os.ReadFile(filepath.Join(out, "stderr.txt"))
	exit, _ := os.ReadFile(filepath.Join(out, "exit.txt"))
	t.Logf("resume %s: %s %s check %q session %q in %.0fs, credits %.4f, %d judge calls, guard log %q\nreply %q\nexit %s\nstderr:\n%s\nstdout:\n%s",
		missing, rep.Outcome, rep.ErrorCode, rep.Check, rep.SessionID, time.Since(start).Seconds(), rep.Credits,
		len(judge.Calls()), logs.lines(), rep.Reply, strings.TrimSpace(string(exit)), stderr, stdout)
	if dir := os.Getenv("AGENTRELAY_KIRO_REAL_OUT"); dir != "" {
		os.WriteFile(filepath.Join(dir, "resume-stdout.jsonl"), stdout, 0o600)
		os.WriteFile(filepath.Join(dir, "resume-stderr.txt"), stderr, 0o600)
		os.WriteFile(filepath.Join(dir, "resume-exit.txt"), exit, 0o600)
	}
	if rep.Outcome != executor.Failed || rep.ErrorCode != ErrResumeFailed || rep.NeedsOwner != "" {
		t.Errorf("result %s %s %s; want failed %s", rep.Outcome, rep.ErrorCode, rep.NeedsOwner, ErrResumeFailed)
	}
	if len(judge.Calls()) != 0 {
		t.Errorf("tools were judged on a resume that failed: %d calls", len(judge.Calls()))
	}
}
