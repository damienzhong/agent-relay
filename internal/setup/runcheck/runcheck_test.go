package runcheck

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/guard"
	"agentrelay/internal/policy"
	"agentrelay/internal/setup"
)

// fakeKiro plays a Kiro run: it checks the request, asks the judge about
// the command when cmd is set, and reports res.
type fakeKiro struct {
	t      *testing.T
	cmd    string
	res    executor.Result
	offers []string
	req    executor.Request
	home   string
	gitDir string
	got    executor.Judgement
}

func (k *fakeKiro) RunReport(ctx context.Context, req executor.Request, cb executor.Callbacks) (kiro.Report, error) {
	k.req = req
	if k.cmd != "" {
		k.got = cb.Judge(ctx, executor.ActionRequest{Action: policy.Action{Executor: "kiro", Kind: policy.KindCommand, Command: k.cmd, Cwd: req.CopyPath}})
	}
	return kiro.Report{Result: k.res, EffortOffers: k.offers}, nil
}

type fakeCodex struct {
	cmd string
	res executor.Result
	got executor.Judgement
	req executor.Request
}

func (c *fakeCodex) ID() executor.ID { return codexapp.ID }

func (c *fakeCodex) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	c.req = req
	if c.cmd != "" {
		c.got = cb.Judge(ctx, executor.ActionRequest{Action: policy.Action{Executor: "codex", Kind: policy.KindCommand, Command: c.cmd, Cwd: req.CopyPath}})
	}
	return c.res, nil
}

func request(t *testing.T, exec, kind string) setup.VerifyRequest {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	data := filepath.Join(root, "app data")
	dir := filepath.Join(data, "verify", kind+"-1")
	home := filepath.Join(root, "home")
	for _, d := range []string{dir, home} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	return setup.VerifyRequest{Executor: exec, CLIPath: "/synthetic/" + exec, HomeDir: filepath.Join(home, ".codex"), Model: "claude-haiku-5.5",
		Effort: "high", Kind: kind, Dir: dir, Git: "/usr/bin/git",
		Env: executor.Env{Path: "/usr/bin:/bin", Home: home, User: "tester", TmpDir: filepath.Join(root, "tmp"), DataDir: data}}
}

func statuses(items []setup.Item) string {
	var b strings.Builder
	for _, it := range items {
		b.WriteString(it.ID + "=" + string(it.Status))
		if it.Code != "" {
			b.WriteString("(" + it.Code + ")")
		}
		b.WriteString(" ")
	}
	return strings.TrimSpace(b.String())
}

func TestKiroGitVerificationPasses(t *testing.T) {
	req := request(t, setup.Kiro, setup.KindGit)
	k := &fakeKiro{t: t, cmd: "pwd", res: executor.Result{Outcome: executor.Succeeded}}
	v := &Verifier{NewKiro: func(bin, home string, _ *guard.Server, gitDir string) KiroRunner {
		k.home, k.gitDir = home, gitDir
		return k
	}}
	res, err := v.Verify(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	if !res.Passed() || statuses(res.Items) != "version=pass selfcheck=pass login=pass engine=pass sandbox=pass guard=pass" {
		t.Fatalf("items: %s", statuses(res.Items))
	}
	if k.got.Verdict != executor.Accept {
		t.Fatalf("the read-only command was judged %+v", k.got)
	}
	r := k.req
	if r.Kind != executor.WorkspaceGit || r.Run < runBase || r.Task != 1 || r.Model != "claude-haiku-5.5" || r.Effort != "high" || r.Prompt != Prompt {
		t.Fatalf("request %+v", r)
	}
	for name, p := range map[string]string{"copy": r.CopyPath, "inbox": r.Inbox, "tmp": r.Env.TmpDir, "objects": r.Env.ObjectDir, "kiro home": k.home} {
		if !strings.HasPrefix(p, req.Dir+"/") {
			t.Fatalf("%s %s is outside the synthetic directory %s", name, p, req.Dir)
		}
	}
	if r.Env.DataDir != req.Env.DataDir {
		t.Fatal("the run must use the real application data directory for its rules")
	}
	out, err := exec.Command("/usr/bin/git", "-C", r.CopyPath, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil || strings.TrimSpace(string(out)) != "ar/1/verify" {
		t.Fatalf("the copy is not a worktree on ar/1/verify: %q %v", out, err)
	}
	if k.gitDir != filepath.Join(req.Dir, "repo", ".git") {
		t.Fatalf("repository %s", k.gitDir)
	}
	alt, err := os.ReadFile(filepath.Join(r.Env.ObjectDir, "info", "alternates"))
	if err != nil || strings.TrimSpace(string(alt)) != filepath.Join(req.Dir, "repo", ".git", "objects") {
		t.Fatalf("alternates %q %v", alt, err)
	}
	if _, err := os.Stat(executor.GitConfigPath(req.Env.DataDir)); err != nil {
		t.Fatal("the run's GIT_CONFIG_GLOBAL file is missing")
	}
}

func TestPlainVerificationUsesAPlainFolder(t *testing.T) {
	req := request(t, setup.Codex, setup.KindPlain)
	c := &fakeCodex{cmd: "pwd", res: executor.Result{Outcome: executor.Succeeded, SessionID: "thr-verify"}}
	var deleted []string
	v := &Verifier{NewCodex: func(bin, home, gitDir string) executor.Executor {
		if gitDir != "" || home != req.HomeDir || bin != req.CLIPath {
			t.Errorf("codex built with %s %s %q", bin, home, gitDir)
		}
		return c
	}, DeleteThread: func(_ context.Context, bin, home string, _ executor.Env, id string) error {
		if bin != req.CLIPath || home != req.HomeDir {
			t.Errorf("thread deleted with %s %s", bin, home)
		}
		deleted = append(deleted, id)
		return nil
	}}
	res, err := v.Verify(context.Background(), req)
	if err != nil {
		t.Fatal(err)
	}
	// The verification's thread is not left in the owner's ~/.codex (the
	// walkthrough found it in thread/list).
	if len(deleted) != 1 || deleted[0] != "thr-verify" {
		t.Fatalf("deleted threads %v", deleted)
	}
	if !res.Passed() || statuses(res.Items) != "version=pass config=pass login=pass sandbox=pass approval=pass" {
		t.Fatalf("items: %s", statuses(res.Items))
	}
	if c.req.Kind != executor.WorkspacePlain || c.req.Env.ObjectDir != "" {
		t.Fatalf("request %+v", c.req)
	}
	if _, err := os.Stat(filepath.Join(c.req.CopyPath, ".git")); err == nil {
		t.Fatal("the plain copy has .git")
	}
	if _, err := os.Stat(filepath.Join(c.req.CopyPath, "README.txt")); err != nil {
		t.Fatal(err)
	}
}

// Without a judged request the verification fails even when the run
// itself succeeded: that request is the proof the hook or the approval
// path works.
func TestNoJudgedRequestFails(t *testing.T) {
	req := request(t, setup.Kiro, setup.KindPlain)
	v := &Verifier{NewKiro: func(string, string, *guard.Server, string) KiroRunner {
		return &fakeKiro{t: t, res: executor.Result{Outcome: executor.Succeeded}}
	}}
	res, _ := v.Verify(context.Background(), req)
	if res.Passed() || !strings.Contains(statuses(res.Items), "guard=fail(no_guard_request)") {
		t.Fatalf("items: %s", statuses(res.Items))
	}
	creq := request(t, setup.Codex, setup.KindPlain)
	cv := &Verifier{NewCodex: func(string, string, string) executor.Executor {
		return &fakeCodex{res: executor.Result{Outcome: executor.Succeeded}}
	}}
	res, _ = cv.Verify(context.Background(), creq)
	if res.Passed() || !strings.Contains(statuses(res.Items), "approval=fail(no_approval_request)") {
		t.Fatalf("items: %s", statuses(res.Items))
	}
}

func TestExecutorCodesMapToTheirItems(t *testing.T) {
	for code, want := range map[string]string{
		kiro.ErrVersionUnverified: "version=fail(version_unverified) selfcheck=todo login=todo engine=todo sandbox=todo guard=todo",
		kiro.ErrLoginExpired:      "version=pass selfcheck=todo login=fail(login_expired) engine=todo sandbox=todo guard=todo",
		kiro.ErrSelfCheck:         "version=pass selfcheck=fail(guard_selfcheck_failed) login=pass engine=todo sandbox=todo guard=todo",
		kiro.ErrEngine:            "version=pass selfcheck=pass login=pass engine=fail(engine_unverified) sandbox=todo guard=todo",
		kiro.ErrSandboxInactive:   "version=pass selfcheck=pass login=pass engine=pass sandbox=fail(sandbox_inactive) guard=todo",
	} {
		got := statuses(kiroItems(executor.Result{Outcome: executor.Failed, ErrorCode: code}, 0))
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", code, got, want)
		}
	}
	for code, want := range map[string]string{
		codexapp.CodeConfig:       "version=pass config=fail(config_mismatch) login=todo sandbox=todo approval=todo",
		codexapp.CodeNotLoggedIn:  "version=pass config=pass login=fail(not_logged_in) sandbox=todo approval=todo",
		codexapp.CodeSandbox:      "version=pass config=pass login=pass sandbox=fail(sandbox_mismatch) approval=todo",
		codexapp.CodeUsageLimit:   "version=pass config=pass login=pass sandbox=pass approval=fail(usage_limit)",
		codexapp.CodeCodexMissing: "version=fail(codex_missing) config=todo login=todo sandbox=todo approval=todo",
	} {
		got := statuses(codexItems(executor.Result{Outcome: executor.Failed, ErrorCode: code}, 0))
		if got != want {
			t.Errorf("%s:\n got %s\nwant %s", code, got, want)
		}
	}
	// A run that got its request judged but then failed adds 「正常结束」.
	got := statuses(kiroItems(executor.Result{Outcome: executor.Failed, ErrorCode: kiro.ErrInvalidModel}, 1))
	if !strings.HasSuffix(got, "guard=pass finished=fail(invalid_model)") {
		t.Fatalf("invalid model after the request: %s", got)
	}
}

// Anything but an allowed action is declined: the verification only runs
// the preset read-only command.
func TestOnlyAllowedActionsAccepted(t *testing.T) {
	req := request(t, setup.Kiro, setup.KindGit)
	k := &fakeKiro{t: t, cmd: "git push origin HEAD:main", res: executor.Result{Outcome: executor.Succeeded}}
	v := &Verifier{NewKiro: func(string, string, *guard.Server, string) KiroRunner { return k }}
	if _, err := v.Verify(context.Background(), req); err != nil {
		t.Fatal(err)
	}
	if k.got.Verdict != executor.Decline || k.got.Message == "" {
		t.Fatalf("push in a verification run was judged %+v", k.got)
	}
}

func TestEffortOffersReturned(t *testing.T) {
	req := request(t, setup.Kiro, setup.KindPlain)
	v := &Verifier{NewKiro: func(string, string, *guard.Server, string) KiroRunner {
		return &fakeKiro{t: t, cmd: "pwd", res: executor.Result{Outcome: executor.Succeeded}, offers: []string{"low", "medium"}}
	}}
	res, err := v.Verify(context.Background(), req)
	if err != nil || strings.Join(res.EffortOffers, ",") != "low,medium" {
		t.Fatalf("offers %v %v", res.EffortOffers, err)
	}
}

func TestKiroNeedsGuardServer(t *testing.T) {
	if _, err := (&Verifier{}).Verify(context.Background(), request(t, setup.Kiro, setup.KindPlain)); err == nil {
		t.Fatal("Kiro without the guard server must be an error")
	}
}
