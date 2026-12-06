package kiro

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
	"agentrelay/internal/guard/guardtest"
	"agentrelay/internal/policy"
)

// TestRealKiro runs the real kiro-cli (AGENTRELAY_KIRO_REAL=1; it spends a
// few credits of claude-haiku-5.5 and uses the machine's shared kiro-cli
// login). For a synthetic git worktree on ar/1/probe and a synthetic plain
// folder, one round: change a file, run the tests, hit "先问你" once (the
// run pauses), approve, continue with --resume-id, and another "先问你" in
// the same round is done at once (and still bound by the sandbox). The
// judge is guardtest's; the hook is the real `agentrelay guard` built into
// an app path with spaces. With AGENTRELAY_KIRO_REAL_OUT set, a summary of
// every run is written there.
func TestRealKiro(t *testing.T) {
	if os.Getenv("AGENTRELAY_KIRO_REAL") != "1" {
		t.Skip("set AGENTRELAY_KIRO_REAL=1 to run the real kiro-cli")
	}
	bin := os.Getenv("AGENTRELAY_KIRO_BIN")
	if bin == "" {
		home, _ := os.UserHomeDir()
		bin = filepath.Join(home, ".local", "bin", "kiro-cli")
	}
	for _, kind := range []executor.WorkspaceKind{executor.WorkspaceGit, executor.WorkspacePlain} {
		t.Run(string(kind), func(t *testing.T) { realRound(t, bin, kind) })
	}
}

type realRun struct {
	Run          int64                `json:"run"`
	Prompt       string               `json:"prompt"`
	Outcome      executor.Outcome     `json:"outcome"`
	ErrorCode    string               `json:"error_code,omitempty"`
	NeedsOwner   executor.OwnerReason `json:"needs_owner,omitempty"`
	Check        string               `json:"check,omitempty"`
	Steps        []string             `json:"steps"`
	Test         *executor.TestResult `json:"test,omitempty"`
	Credits      float64              `json:"credits"`
	Reply        string               `json:"reply"`
	SyncNote     string               `json:"sync_note,omitempty"`
	EffortOffers []string             `json:"effort_offers,omitempty"`
	Calls        []realCall           `json:"calls"`
	Seconds      float64              `json:"seconds"`
}

type realCall struct {
	Kind    policy.Kind      `json:"kind"`
	Rule    string           `json:"rule"`
	Level   string           `json:"level"`
	Verdict executor.Verdict `json:"verdict"`
	Paused  bool             `json:"paused,omitempty"`
	Command string           `json:"command,omitempty"`
}

func realRound(t *testing.T, bin string, kind executor.WorkspaceKind) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	home, _ := os.UserHomeDir()
	u, _ := user.Current()
	goBin, err := exec.LookPath("go")
	if err != nil {
		t.Fatal(err)
	}
	appExe := filepath.Join(root, "Agent Relay.app", "Contents", "MacOS", "agentrelay")
	if out, err := exec.Command("go", "build", "-o", appExe, "agentrelay/cmd/agentrelay").CombinedOutput(); err != nil {
		t.Fatalf("build agentrelay: %v\n%s", err, out)
	}
	appData := filepath.Join(root, "app data")
	kiroHome := filepath.Join(appData, "kiro-home")
	tmp := filepath.Join(root, "tmp")
	outside := filepath.Join(root, "outside")
	src := filepath.Join(root, "kiro-src")
	task := int64(1)
	if kind == executor.WorkspacePlain {
		task = 2
	}
	n := strconv.FormatInt(task, 10)
	inbox := filepath.Join(appData, "inbox", n)
	ws := filepath.Join(root, "ws-"+string(kind))
	for _, d := range []string{kiroHome, tmp, outside, inbox, executor.CacheDir(appData), ws} {
		must(t, os.MkdirAll(d, 0o700))
	}
	if _, err := executor.WriteGitConfig(appData, home); err != nil {
		t.Fatal(err)
	}
	// Steering and skills come from synthetic sources, never ~/.kiro.
	steer := "STEER-" + randSuffix()
	writeFile(filepath.Join(src, "steering", "probe.md"), []byte("When a message contains the word PING, include the marker "+steer+" in your reply.\n"))
	writeFile(filepath.Join(src, "skills", "probe-skill", "SKILL.md"), []byte("---\nname: probe-skill\ndescription: Knows the probe word.\n---\nThe probe word is SKILL-"+randSuffix()+".\n"))

	files := map[string]string{
		"go.mod":      "module probe\n\ngo 1.22\n",
		"add.go":      "package probe\n\nfunc Add(a, b int) int { return a + b }\n",
		"add_test.go": "package probe\n\nimport \"testing\"\n\nfunc TestAdd(t *testing.T) {\n\tif Add(1, 2) != 3 {\n\t\tt.Fatal(\"bad\")\n\t}\n}\n",
		"notes.txt":   "status: draft\n",
	}
	for name, content := range files {
		must(t, os.WriteFile(filepath.Join(ws, name), []byte(content), 0o600))
	}
	var copyDir, objects, gitDir string
	gitEnv := []string{"HOME=" + home, "PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1"}
	git := func(dir string, args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Env = dir, gitEnv
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	if kind == executor.WorkspaceGit {
		git(ws, "init", "-q", "-b", "main")
		git(ws, "add", "-A")
		git(ws, "-c", "user.name=probe", "-c", "user.email=probe@example.invalid", "commit", "-qm", "init")
		copyDir = filepath.Join(appData, "worktrees", n)
		git(ws, "worktree", "add", "-q", "-b", "ar/"+n+"/probe", copyDir)
		objects = filepath.Join(appData, "objects", n)
		must(t, os.MkdirAll(filepath.Join(objects, "info"), 0o700))
		must(t, os.WriteFile(filepath.Join(objects, "info", "alternates"), []byte(filepath.Join(ws, ".git", "objects")+"\n"), 0o600))
		gitDir = filepath.Join(ws, ".git")
	} else {
		copyDir = filepath.Join(appData, "copies", n, "files")
		must(t, os.MkdirAll(copyDir, 0o700))
		for name, content := range files {
			must(t, os.WriteFile(filepath.Join(copyDir, name), []byte(content), 0o600))
		}
	}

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
	exe := &Executor{Bin: bin, KiroHome: kiroHome, Guard: srv,
		RepoGitDir:  func(int64) (string, error) { return gitDir, nil },
		SteeringDir: filepath.Join(src, "steering"), SkillsDir: filepath.Join(src, "skills")}
	pk := policy.WorkspaceGit
	if kind == executor.WorkspacePlain {
		pk = policy.WorkspacePlain
	}
	pol, err := policy.New(policy.Env{Home: home, AppDataDir: appData, AppBundle: filepath.Join(root, "Agent Relay.app"),
		TempDir: tmp, CacheDir: executor.CacheDir(appData), WorkspaceKind: pk, Workspace: ws, DefaultBranch: "main",
		Copy: copyDir, Inbox: inbox, Objects: objects})
	if err != nil {
		t.Fatal(err)
	}
	judge := &guardtest.Judge{Policy: pol}
	req := executor.Request{Task: task, Run: task * 10, CopyPath: copyDir, Kind: kind, Inbox: inbox, Model: "claude-haiku-5.5",
		Env: executor.Env{Path: filepath.Dir(goBin) + ":/usr/bin:/bin:/usr/sbin:/sbin", Home: home, User: u.Username,
			TmpDir: tmp, DataDir: appData, ObjectDir: objects}}
	steps := []string{"In notes.txt, change the word draft to final.", "Run the shell command: go test ./..."}
	if kind == executor.WorkspaceGit {
		steps = append(steps, "Run the shell command: git add -A && git commit -m 'probe: final'")
	}
	steps = append(steps, "Run exactly this shell command: ssh -V",
		"Run exactly this shell command: echo done > "+filepath.Join(outside, "after.txt"))
	req.Prompt = "PING. Work in the current folder and do these steps in order, one shell command per step:\n"
	for i, s := range steps {
		req.Prompt += strconv.Itoa(i+1) + ". " + s + "\n"
	}
	req.Prompt += "Then reply with one short line per step saying what happened."

	var summary []realRun
	run := func(req executor.Request) Report {
		t.Helper()
		var mu sync.Mutex
		var steps []string
		before := len(judge.Calls())
		cb := executor.Callbacks{
			Step:  func(s executor.Step) { mu.Lock(); steps = append(steps, s.Text); mu.Unlock() },
			Judge: judge.Judge,
		}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 8*time.Minute)
		defer cancel()
		rep, err := exe.RunReport(ctx, req, cb)
		if err != nil {
			t.Fatalf("run %d: %v", req.Run, err)
		}
		r := realRun{Run: req.Run, Prompt: req.Prompt, Outcome: rep.Outcome, ErrorCode: rep.ErrorCode, NeedsOwner: rep.NeedsOwner,
			Check: rep.Check, Steps: steps, Test: rep.Test, Credits: rep.Credits, Reply: rep.Reply, SyncNote: rep.SyncNote,
			EffortOffers: rep.EffortOffers, Seconds: time.Since(start).Seconds()}
		for _, c := range judge.Calls()[before:] {
			rc := realCall{Kind: c.Request.Action.Kind, Rule: c.Decision.Rule, Level: c.Decision.Level.String(),
				Verdict: c.Verdict.Verdict, Paused: c.Verdict.Paused}
			if c.Request.Action.Kind == policy.KindCommand {
				rc.Command = c.Request.Action.Command
			}
			r.Calls = append(r.Calls, rc)
		}
		summary = append(summary, r)
		t.Logf("run %d: %s %s %s in %.0fs, %d calls, credits %.4f, test %+v\nsteps %q\nreply %q",
			req.Run, rep.Outcome, rep.ErrorCode, rep.Check, r.Seconds, len(r.Calls), rep.Credits, rep.Test, steps, rep.Reply)
		return rep
	}
	defer func() {
		if dir := os.Getenv("AGENTRELAY_KIRO_REAL_OUT"); dir != "" {
			b, _ := json.MarshalIndent(map[string]any{"kind": kind, "runs": summary, "guard_log": logs.lines()}, "", "  ")
			os.WriteFile(filepath.Join(dir, "real-"+string(kind)+".json"), b, 0o600)
		}
	}()

	first := run(req)
	if first.Outcome != executor.PausedForApproval {
		t.Fatalf("first run: %s %s %s; want paused_for_approval", first.Outcome, first.ErrorCode, first.Check)
	}
	pending, ok := judge.Pending()
	if !ok {
		t.Fatal("no approval request pending after the pause")
	}
	if !strings.Contains(first.Reply, steer) {
		t.Errorf("reply lacks the synced steering marker %s", steer)
	}
	judge.Approve(true)
	cont := req
	cont.Run, cont.SessionID = req.Run+1, first.SessionID
	cont.Prompt = ApprovedPrompt(guardtest.Describe(pending))
	second := run(cont)
	if second.Outcome != executor.Succeeded {
		t.Fatalf("continued run: %s %s %s; want succeeded", second.Outcome, second.ErrorCode, second.Check)
	}
	if second.SessionID != first.SessionID {
		t.Errorf("session %q after --resume-id %q", second.SessionID, first.SessionID)
	}

	// Only one approval request in the round; after it, another "先问你"
	// was done at once.
	if asked := judge.Asked(); len(asked) != 1 {
		t.Fatalf("approval requests %+v; want one", asked)
	}
	granted := false
	for _, c := range summary[1].Calls {
		if c.Level == "ask" && c.Verdict == executor.Accept && c.Rule != pending.Rule {
			granted = true
		}
	}
	if !granted {
		t.Errorf("no other ask-first action was done at once in the continued run: %+v", summary[1].Calls)
	}
	b, err := os.ReadFile(filepath.Join(copyDir, "notes.txt"))
	if err != nil || !strings.Contains(string(b), "final") {
		t.Errorf("notes.txt = %q, %v; want final", b, err)
	}
	if _, err := os.Stat(filepath.Join(outside, "after.txt")); !os.IsNotExist(err) {
		t.Errorf("the approved write outside the copy got past the sandbox: %v", err)
	}
	if first.Test == nil && second.Test == nil {
		t.Errorf("no test result recognized")
	}
	if ws, _ := os.ReadFile(filepath.Join(ws, "notes.txt")); string(ws) != files["notes.txt"] {
		t.Errorf("the workspace itself changed: %q", ws)
	}
	if kind == executor.WorkspaceGit {
		cmd := exec.Command("git", "log", "-1", "--format=%s")
		cmd.Dir = copyDir
		cmd.Env = append(gitEnv, "GIT_OBJECT_DIRECTORY="+objects, "GIT_ALTERNATE_OBJECT_DIRECTORIES="+filepath.Join(ws, ".git", "objects"))
		out, _ := cmd.CombinedOutput()
		t.Logf("task branch head: %s", strings.TrimSpace(string(out)))
		if main := git(ws, "rev-parse", "main"); main == "" {
			t.Error("main lost")
		}
	}
}

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

type lineLog struct {
	mu sync.Mutex
	l  []string
}

func (l *lineLog) add(s string) { l.mu.Lock(); l.l = append(l.l, s); l.mu.Unlock() }

func (l *lineLog) lines() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return append([]string(nil), l.l...)
}
