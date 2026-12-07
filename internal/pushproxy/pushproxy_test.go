package pushproxy

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// sharedHas reports whether the repository's own object store has obj.
func sharedHas(repo, obj string) bool {
	return exec.Command(realGit, "-C", repo, "cat-file", "-e", obj).Run() == nil
}

// Guard (design「数据模型」, 代推只用 refs/heads/<任务分支>:refs/heads/<任务分支>):
// the AI asks for git push origin HEAD:main, which Policy refuses, and
// git push origin HEAD:other, which Policy makes a proxied push to origin.
// Approved, the remote gets only ar/<n>/<slug>: main and other stay, and
// the annotated tag that the user's push.followTags would add stays local.
// The push is the hardened one: exactly the task refspec, the user's
// pre-push hook, signing, tags and submodules overridden, GIT_DIR from the
// database, the system config read (no GIT_CONFIG_NOSYSTEM), no prompt,
// GIT_ASKPASS and SSH_ASKPASS gone, only the shared object store.
func TestPushOnlyTaskBranch(t *testing.T) {
	f := newFixture(t)
	t.Setenv("GIT_ASKPASS", "/synthetic/askpass.sh")
	t.Setenv("SSH_ASKPASS", "/synthetic/ssh-askpass")
	pol, err := policy.New(policy.Env{Home: os.Getenv("HOME"), AppDataDir: f.app, WorkspaceKind: policy.WorkspaceGit,
		Workspace: f.repo, DefaultBranch: "main", Copy: f.copy.Path, Objects: f.copy.ObjectDir})
	if err != nil {
		t.Fatal(err)
	}
	if d := pol.Decide(policy.Action{Executor: "codex", Kind: policy.KindCommand, Command: "git push origin HEAD:main", Cwd: f.copy.Path}); d.Level != policy.Deny || d.Proxy {
		t.Fatalf("HEAD:main = %+v, want Deny without proxy", d)
	}
	d := pol.Decide(policy.Action{Executor: "codex", Kind: policy.KindCommand, Command: "git push origin HEAD:other", Cwd: f.copy.Path})
	if d.Level != policy.Ask || !d.Proxy || d.ProxyKind != policy.ProxyPush || d.Remote != "origin" {
		t.Fatalf("HEAD:other = %+v, want a proxied push to origin", d)
	}
	git(t, f.repo, "config", "push.followTags", "true")
	f.ai(t, "tag", "-a", "-m", "release", "v9")
	before := refs(t, f.bare)

	res := f.run(t, f.request(d.ProxyKind, d.Remote))
	branch := f.copy.Branch
	if !res.OK || !res.Pushed || res.Code != "" || res.Remote != "origin" || res.Branch != branch ||
		res.Message != "已把 "+branch+" 推到 origin 的同名分支" {
		t.Fatalf("result = %+v", res)
	}
	want := maps.Clone(before)
	want["refs/heads/"+branch] = f.aiTip
	if got := refs(t, f.bare); !maps.Equal(got, want) {
		t.Errorf("remote refs = %v\nwant %v", got, want)
	}
	if got := git(t, f.bare, "show", branch+":login.txt"); got != "fixed" {
		t.Errorf("remote login.txt = %q", got)
	}
	ref := "refs/heads/" + branch
	wantArgs := []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "-c", "core.askPass=", "push", "--porcelain", "--no-verify",
		"--no-signed", "--no-follow-tags", "--recurse-submodules=no", "origin", ref + ":" + ref}
	if pushes := f.pushCalls(t); len(pushes) != 1 || !slices.Equal(pushes[0], wantArgs) {
		t.Errorf("pushes = %q\nwant one %q", pushes, wantArgs)
	}
	env := strings.Split(strings.TrimSpace(readFile(t, filepath.Join(f.wrap, "push-env"))), "\n")
	for _, kv := range []string{"GIT_DIR=" + filepath.Join(f.repo, ".git"), "GIT_TERMINAL_PROMPT=0", "GIT_INDEX_FILE=/dev/null"} {
		if !slices.Contains(env, kv) {
			t.Errorf("push env %q lacks %s", env, kv)
		}
	}
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "GIT_CONFIG_NOSYSTEM", "GIT_ASKPASS", "SSH_ASKPASS", "GIT_OBJECT_DIRECTORY", "GIT_WORK_TREE":
			t.Errorf("push env has %s", kv)
		}
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"succeeded/"}) {
		t.Errorf("proxy_action = %q", got)
	}
	if got := f.audits(t); !slices.Equal(got, []string{fmt.Sprintf("push origin ar/%d/succeeded", f.in.Number)}) {
		t.Errorf("audit = %q", got)
	}
}

// Guard (design「数据模型」, AgentRelay 的 git 调用一律设 GIT_DIR、
// core.fsmonitor=false、core.hooksPath=/dev/null): the worktree's .git
// points at a forged repository whose core.fsmonitor and hooks run a
// marker script, the user's repository has a pre-push hook and fsmonitor
// configured. Pushing and opening the PR (gh runs git status where it
// runs) run none of them, while git in the worktree and the user's own
// push do.
func TestForgedConfigAndUserHooksNotRun(t *testing.T) {
	f := newFixture(t)
	f.githubRemote(t)
	evil, mark := marker(t)
	dir := tempDir(t)
	fake := filepath.Join(dir, "fake")
	git(t, dir, "init", "-q", fake)
	git(t, fake, "config", "core.fsmonitor", evil)
	hooks := filepath.Join(dir, "hooks")
	if err := os.Mkdir(hooks, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, h := range []string{"pre-push", "post-checkout", "reference-transaction", "post-index-change"} {
		if err := os.Symlink(evil, filepath.Join(hooks, h)); err != nil {
			t.Fatal(err)
		}
	}
	git(t, fake, "config", "core.hooksPath", hooks)
	writeFile(t, filepath.Join(f.copy.Path, ".git"), "gitdir: "+filepath.Join(fake, ".git")+"\n")
	if err := os.Symlink(evil, filepath.Join(f.repo, ".git", "hooks", "pre-push")); err != nil {
		t.Fatal(err)
	}
	git(t, f.repo, "config", "core.fsmonitor", evil)
	gitEnv(t, nil, f.copy.Path, "status", "--porcelain")
	if !exists(mark) {
		t.Fatal("control: git in the worktree did not run the forged fsmonitor")
	}
	os.Remove(mark)

	gh := fakeGH(t)
	writeFile(t, filepath.Join(gh, "logged-in"), "")
	req := f.request(policy.ProxyPR, "origin")
	req.PATH = gh
	res := f.run(t, req)
	if !res.OK || !res.Pushed || res.PRURL == "" {
		t.Fatalf("result = %+v", res)
	}
	if exists(mark) {
		t.Errorf("the push or gh ran the forged config or a hook: %q", readFile(t, mark))
	}
	if env := readFile(t, filepath.Join(gh, "env.log")); !strings.Contains(env, "CWD /\n") {
		t.Errorf("gh did not run from /: %q", env)
	}

	git(t, f.repo, "push", "-q", f.bare, "main:refs/heads/control")
	if !exists(mark) {
		t.Error("control: the user's own push did not run pre-push")
	}
}

// A remote name that is not configured is refused before git runs, even
// when a repository of that name sits in the workspace directory, where
// git push would otherwise have taken it as a path.
func TestRemoteNotConfigured(t *testing.T) {
	f := newFixture(t)
	trap := filepath.Join(f.repo, "upstream")
	git(t, f.repo, "init", "-q", "--bare", trap)
	res := f.run(t, f.request(policy.ProxyPush, "upstream"))
	if res.OK || res.Pushed || res.Code != CodeNotConfigured || res.Message != "没有推送：仓库里没有名为 upstream 的远端" {
		t.Fatalf("result = %+v", res)
	}
	if pushes := f.pushCalls(t); len(pushes) != 0 {
		t.Errorf("git pushed: %q", pushes)
	}
	if got := refs(t, trap); len(got) != 0 {
		t.Errorf("trap repository got %v", got)
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"failed/remote_not_configured"}) {
		t.Errorf("proxy_action = %q", got)
	}
	if got := f.audits(t); !slices.Equal(got, []string{fmt.Sprintf("push upstream ar/%d/failed", f.in.Number)}) {
		t.Errorf("audit = %q", got)
	}
	cmd := f.copy.Repo.Command(f.ctx, true, nil, pushArgs("upstream", f.copy.Branch)...)
	if out, err := cmd.CombinedOutput(); err != nil || len(refs(t, trap)) == 0 {
		t.Fatalf("control: the same push without the check did not reach %s: %v\n%s", trap, err, out)
	}
}

// A remote that refuses the update gets one push and the refusal is
// reported as it is: the client-side non-fast-forward check (the bare
// remote also has receive.denyNonFastForwards) and a pre-receive hook.
func TestRemoteRejects(t *testing.T) {
	t.Run("non-fast-forward", func(t *testing.T) {
		f := newFixture(t)
		git(t, f.bare, "config", "receive.denyNonFastForwards", "true")
		if res := f.run(t, f.request(policy.ProxyPush, "")); !res.OK {
			t.Fatalf("first push: %+v", res)
		}
		pushed := refs(t, f.bare)
		f.ai(t, "reset", "-q", "--hard", f.copy.Base)
		writeFile(t, filepath.Join(f.copy.Path, "login.txt"), "rewritten\n")
		f.ai(t, "add", "login.txt")
		f.ai(t, "commit", "-q", "-m", "rewrite")
		calls := len(f.pushCalls(t))

		res := f.run(t, f.request(policy.ProxyPush, ""))
		if res.OK || res.Pushed || res.Code != CodeNonFastForward || res.Message != "推送被拒绝（[rejected] non-fast-forward），没有重试" {
			t.Errorf("result = %+v", res)
		}
		if n := len(f.pushCalls(t)) - calls; n != 1 {
			t.Errorf("%d pushes for one request, want 1", n)
		}
		if got := refs(t, f.bare); !maps.Equal(got, pushed) {
			t.Errorf("remote refs changed: %v", got)
		}
		if got := f.proxyRows(t); !slices.Equal(got, []string{"succeeded/", "failed/non_fast_forward"}) {
			t.Errorf("proxy_action = %q", got)
		}
	})
	t.Run("pre-receive hook", func(t *testing.T) {
		f := newFixture(t)
		script(t, filepath.Join(f.bare, "hooks", "pre-receive"), "echo 'synthetic policy: pushes are frozen' >&2\nexit 1\n")
		before := refs(t, f.bare)
		res := f.run(t, f.request(policy.ProxyPush, "origin"))
		if res.OK || res.Pushed || res.Code != CodeRemoteRejected || res.Message != "推送被拒绝（[remote rejected] pre-receive hook declined），没有重试" {
			t.Errorf("result = %+v", res)
		}
		if n := len(f.pushCalls(t)); n != 1 {
			t.Errorf("%d pushes, want 1", n)
		}
		if got := refs(t, f.bare); !maps.Equal(got, before) {
			t.Errorf("remote refs changed: %v", got)
		}
		if got := f.proxyRows(t); !slices.Equal(got, []string{"failed/remote_rejected"}) {
			t.Errorf("proxy_action = %q", got)
		}
	})
}

// Guard (design「数据模型」, proxy_action 在重启时由 running 记为 unknown),
// end to end with task 2's Recover: the push reaches the remote, then
// AgentRelay dies before recording the outcome. The restart marks the
// proxy_action unknown and requeues the round with the replay note; the
// late outcome of the old process is refused, and the replay cannot push
// with the pre-restart approval: the remote received exactly one push.
// Pushing again takes a new approval.
func TestRestartDoesNotPushAgain(t *testing.T) {
	f := newFixture(t)
	received := filepath.Join(tempDir(t), "received")
	script(t, filepath.Join(f.bare, "hooks", "post-receive"), "cat >> "+strconv.Quote(received)+"\n")
	writeFile(t, filepath.Join(f.wrap, "block-after-push"), "")
	ctx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	type outcome struct {
		res Result
		err error
	}
	done := make(chan outcome, 1)
	req := f.request(policy.ProxyPush, "origin")
	go func() {
		res, err := f.proxy.Run(ctx, req)
		done <- outcome{res, err}
	}()
	waitFor(t, filepath.Join(f.wrap, "pushed"))
	if got := refs(t, f.bare)["refs/heads/"+f.copy.Branch]; got != f.aiTip {
		t.Fatalf("control: the push did not reach the remote (%q)", got)
	}

	// The restart: a new process opens the database and recovers.
	db, s := openStore(t, f.dbPath)
	rec, err := s.Recover(f.ctx, func(task.PendingCheck) bool { return true })
	if err != nil {
		t.Fatal(err)
	}
	var proxyIDs []int64
	rows, err := db.Query(`SELECT id FROM proxy_action ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		proxyIDs = append(proxyIDs, id)
	}
	rows.Close()
	if len(proxyIDs) != 1 || !slices.Equal(rec.UnknownProxies, proxyIDs) {
		t.Errorf("proxy actions %v, recovered as unknown %v: the push was not recorded as running before it started", proxyIDs, rec.UnknownProxies)
	}
	if !slices.Contains(rec.Requeued, f.in.RoundID) || len(rec.Runs) != 1 {
		t.Fatalf("recovered %+v", rec)
	}
	var prompt string
	if err := db.QueryRow(`SELECT prompt FROM round WHERE id=?`, f.in.RoundID).Scan(&prompt); err != nil || !strings.HasPrefix(prompt, task.ReplayNote+task.ReplayUnknownPush) {
		t.Errorf("replay prompt %q, %v", prompt, err)
	}

	cancel() // the old process is gone; its late outcome must not overwrite unknown
	select {
	case o := <-done:
		if !errors.Is(o.err, task.ErrConflict) {
			t.Errorf("late outcome recorded: %+v, %v", o.res, o.err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the blocked push did not stop")
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"unknown/"}) {
		t.Errorf("proxy_action = %q", got)
	}
	if got := f.audits(t); !slices.Equal(got, []string{fmt.Sprintf("push origin ar/%d/unknown", f.in.Number)}) {
		t.Errorf("audit = %q", got)
	}

	// The replay runs, commits more and asks to push again.
	if err := s.Claim(f.ctx, rec.Runs[0], 4343, fixedNow); err != nil {
		t.Fatal(err)
	}
	writeFile(t, filepath.Join(f.copy.Path, "more.txt"), "more\n")
	f.ai(t, "add", "more.txt")
	f.ai(t, "commit", "-q", "-m", "more")
	os.Remove(filepath.Join(f.wrap, "block-after-push"))
	replay := &Proxy{Store: s}
	if _, err := replay.Run(f.ctx, req); !errors.Is(err, ErrNotGranted) {
		t.Errorf("push with the pre-restart approval: %v, want ErrNotGranted", err)
	}
	if got := refs(t, f.bare)["refs/heads/"+f.copy.Branch]; got != f.aiTip {
		t.Errorf("remote branch moved to %s with the pre-restart approval", got)
	}
	if r, err := s.RequestApproval(f.ctx, task.ApprovalInput{RunID: rec.Runs[0], RuleID: policy.RulePush, Summary: "git push", Proxied: true}); err != nil || r.Granted || r.ApprovalID == 0 {
		t.Errorf("the replay's push should wait for a new approval: %+v, %v", r, err)
	}
	if n := strings.Count(readFile(t, received), "\n"); n != 1 {
		t.Errorf("the remote received %d pushes, want 1", n)
	}
	if got := f.proxyRows(t); len(got) != 1 {
		t.Errorf("proxy_action = %q", got)
	}
}

// Before pushing, the task's objects are verified and merged into the
// shared store; the push reads only that store and the remote has every
// object of the branch.
func TestObjectsVerifiedBeforePush(t *testing.T) {
	f := newFixture(t)
	if sharedHas(f.repo, f.aiTip) {
		t.Fatal("control: the AI's commit is already in the shared store")
	}
	if res := f.run(t, f.request(policy.ProxyPush, "origin")); !res.OK {
		t.Fatalf("result = %+v", res)
	}
	if !sharedHas(f.repo, f.aiTip) {
		t.Error("the AI's commit was not merged into the shared store")
	}
	git(t, f.bare, "fsck", "--full", "--strict", "--no-progress")
	if got := git(t, f.bare, "rev-parse", "refs/heads/"+f.copy.Branch); got != f.aiTip {
		t.Errorf("remote branch = %s, want %s", got, f.aiTip)
	}
	if got := git(t, f.bare, "show", f.copy.Branch+":login.txt"); got != "fixed" {
		t.Errorf("remote login.txt = %q", got)
	}
}

// An object of the branch swapped for other content (task 1, P14) fails
// verification: nothing is merged, git never pushes and the remote is
// unchanged.
func TestCorruptObjectsNotPushed(t *testing.T) {
	f := newFixture(t)
	blob := f.ai(t, "rev-parse", "HEAD:login.txt")
	evilFile := filepath.Join(tempDir(t), "evil")
	writeFile(t, evilFile, "evil\n")
	evil := f.ai(t, "hash-object", "-w", evilFile)
	blobPath := filepath.Join(f.copy.ObjectDir, blob[:2], blob[2:])
	os.Chmod(blobPath, 0o644)
	writeFile(t, blobPath, readFile(t, filepath.Join(f.copy.ObjectDir, evil[:2], evil[2:])))
	before := refs(t, f.bare)

	res := f.run(t, f.request(policy.ProxyPush, "origin"))
	if res.OK || res.Pushed || res.Code != CodeObjectsCorrupt {
		t.Fatalf("result = %+v", res)
	}
	if pushes := f.pushCalls(t); len(pushes) != 0 {
		t.Errorf("git pushed: %q", pushes)
	}
	if got := refs(t, f.bare); !maps.Equal(got, before) {
		t.Errorf("remote refs changed: %v", got)
	}
	if sharedHas(f.repo, f.aiTip) {
		t.Error("objects merged despite the failed verification")
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"failed/objects_corrupt"}) {
		t.Errorf("proxy_action = %q", got)
	}
}

// A push that does not finish within the timeout is stopped with its whole
// process group and reported as unknown, not retried.
func TestTimeout(t *testing.T) {
	f := newFixture(t)
	writeFile(t, filepath.Join(f.wrap, "hang-push"), "")
	f.proxy.Timeout = 3 * time.Second // the merge before the push fits in it even on a loaded machine
	start := time.Now()
	res := f.run(t, f.request(policy.ProxyPush, "origin"))
	if elapsed := time.Since(start); elapsed > 15*time.Second {
		t.Errorf("Run took %v", elapsed)
	}
	if res.OK || res.Pushed || res.Code != CodeTimeout || res.Message != "推送超过 3 秒没有完成，已中止，结果不明，回到电脑看一下" {
		t.Errorf("result = %+v", res)
	}
	pid, err := strconv.Atoi(strings.TrimSpace(readFile(t, filepath.Join(f.wrap, "hang.pid"))))
	if err != nil {
		t.Fatal(err)
	}
	if err := syscall.Kill(pid, 0); err == nil {
		t.Errorf("the hanging git (pid %d) is still running", pid)
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"failed/timeout"}) {
		t.Errorf("proxy_action = %q", got)
	}
}

// Only the round's current grant runs a proxy: an unknown approval, or the
// grant of a round that has ended, runs nothing and records nothing.
func TestNotGranted(t *testing.T) {
	f := newFixture(t)
	other := f.request(policy.ProxyPush, "origin")
	other.ApprovalID = f.grant + 100
	if _, err := f.proxy.Run(f.ctx, other); !errors.Is(err, ErrNotGranted) {
		t.Errorf("unknown approval: %v", err)
	}
	if _, err := f.store.FinishRun(f.ctx, f.in.RunID, task.FinishInput{State: task.RunSucceeded}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.proxy.Run(f.ctx, f.request(policy.ProxyPush, "origin")); !errors.Is(err, ErrNotGranted) {
		t.Errorf("grant of an ended round: %v", err)
	}
	if _, err := f.proxy.Run(f.ctx, Request{ApprovalID: f.grant, Kind: "deploy", Copy: f.copy}); err == nil || errors.Is(err, ErrNotGranted) {
		t.Errorf("unknown kind: %v", err)
	}
	if got := f.proxyRows(t); len(got) != 0 {
		t.Errorf("proxy_action = %q", got)
	}
	if len(f.gitCalls(t)) != 0 {
		t.Errorf("git ran: %q", f.gitCalls(t))
	}
}
