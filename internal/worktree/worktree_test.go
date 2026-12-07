package worktree

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestMain isolates git from the real user: HOME is a temporary directory
// with its own .gitconfig, inherited GIT_* variables are cleared and system
// config is ignored. The package's own calls read the global config from
// this HOME (they clear GIT_CONFIG_GLOBAL).
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "agentrelay-worktree-test-")
	if err != nil {
		panic(err)
	}
	home := filepath.Join(dir, "home")
	if err := os.Mkdir(home, 0o700); err != nil {
		panic(err)
	}
	cfg := "[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n[user]\n\tname = Relay Test\n\temail = relay-test@example.invalid\n"
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte(cfg), 0o600); err != nil {
		panic(err)
	}
	for _, kv := range os.Environ() {
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") {
			os.Unsetenv(k)
		}
	}
	os.Unsetenv("XDG_CONFIG_HOME")
	os.Setenv("HOME", home)
	os.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

// run runs plain git in dir, the way the user would.
func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return runEnv(t, nil, dir, args...)
}

func runEnv(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// ai runs git in the worktree the way the executors do: discovered through
// the worktree's .git file, with the task's object directory.
func ai(t *testing.T, c Copy, args ...string) string {
	t.Helper()
	return runEnv(t, []string{"GIT_OBJECT_DIRECTORY=" + c.ObjectDir}, c.Path, args...)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func exists(path string) bool {
	_, err := os.Lstat(path)
	return err == nil
}

// tempDir returns a symlink-resolved temp dir (macOS /var -> /private/var).
func tempDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

// newRepo creates a repository with one commit on main: a.txt and c.txt.
func newRepo(t *testing.T) string {
	t.Helper()
	repo := filepath.Join(tempDir(t), "repo")
	if err := os.Mkdir(repo, 0o755); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "init", "-q")
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n2\n3\n")
	writeFile(t, filepath.Join(repo, "c.txt"), "x\n")
	run(t, repo, "add", "-A")
	run(t, repo, "commit", "-q", "-m", "init")
	return repo
}

// copyFor describes task n of repo under the application data directory app.
func copyFor(t *testing.T, repo, app string, n int, slug string) Copy {
	t.Helper()
	base, err := Repo{Dir: repo}.DefaultBranchCommit(context.Background(), "main")
	if err != nil {
		t.Fatal(err)
	}
	return Copy{
		Repo:      Repo{Dir: repo},
		Number:    n,
		Path:      Path(filepath.Join(app, "worktrees"), n),
		Branch:    BranchName(n, slug),
		Base:      base,
		ObjectDir: filepath.Join(app, "objects", fmt.Sprint(n)),
	}
}

// newCopy creates task n's copy.
func newCopy(t *testing.T, repo, app string, n int) Copy {
	t.Helper()
	c := copyFor(t, repo, app, n, "")
	if err := c.Create(context.Background()); err != nil {
		t.Fatal(err)
	}
	return c
}

// runErr runs plain git in dir and returns only whether it failed.
func runErr(dir string, args ...string) error {
	return exec.Command("git", append([]string{"-C", dir}, args...)...).Run()
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	return exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run() == nil
}

// sharedHas reports whether the repository's own object store (no task
// object directory) has obj.
func sharedHas(repo, obj string) bool {
	return exec.Command("git", "-C", repo, "cat-file", "-e", obj).Run() == nil
}

func TestSlug(t *testing.T) {
	for _, c := range []struct{ msg, want string }{
		{"修复登录页面的样式", ""},
		{"", ""},
		{"!!! ... ？？", ""},
		{"Fix the login page bug", "fix-the-login"},
		{"修复login页面的Bug和CSS", "login-bug-css"},
		{"fix: README.md, typo!", "fix-readme-md"},
		{"Supercalifragilisticexpialidocious word", "supercalifragilisticexpi"},
		{"internationalization localization x", "internationalization-loc"},
		{"abcdefghijklmnopqrstuvw x", "abcdefghijklmnopqrstuvw"}, // cut lands on the hyphen
		{"升级 Go 1.27 到 v2", "go-1-27"},
		{"2026 年 Q3 报表", "2026-q3"},
		{"café naïve résumé", "caf-na-ve"},
		{"snake_case_name", "snake-case-name"},
	} {
		got := Slug(c.msg)
		if got != c.want {
			t.Errorf("Slug(%q) = %q, want %q", c.msg, got, c.want)
		}
		if len(got) > 24 || strings.HasSuffix(got, "-") || strings.Trim(got, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
			t.Errorf("Slug(%q) = %q violates [a-z0-9-]{0,24} without trailing hyphen", c.msg, got)
		}
	}
}

func TestBranchName(t *testing.T) {
	for _, c := range []struct {
		n    int
		slug string
		want string
	}{
		{14, "", "ar/14/task"},
		{14, Slug("修复登录页面"), "ar/14/task"},
		{7, Slug("Fix login"), "ar/7/fix-login"},
	} {
		got := BranchName(c.n, c.slug)
		if got != c.want {
			t.Errorf("BranchName(%d, %q) = %q, want %q", c.n, c.slug, got, c.want)
		}
		if !branchRE.MatchString(got) {
			t.Errorf("%q does not pass the copy check", got)
		}
	}
}

func TestHardenedEnv(t *testing.T) {
	base := []string{
		"HOME=/h", "PATH=/bin", "LANG=zh_CN.UTF-8", "LC_ALL=zh_CN.UTF-8",
		"GIT_ASKPASS=/x/askpass.sh", "SSH_ASKPASS=/x/ssh-askpass", "GIT_CONFIG_GLOBAL=/x/cfg",
		"GIT_DIR=/elsewhere", "GIT_EXEC_PATH=/x", "GIT_CONFIG_PARAMETERS='core.fsmonitor'='/x/fsm'",
		"GIT_CONFIG_COUNT=1", "GIT_CONFIG_KEY_0=core.hooksPath", "GIT_CONFIG_VALUE_0=/x",
	}
	got := hardenedEnv(base, "/repo/.git", false, []string{"GIT_WORK_TREE=/wt"})
	want := []string{
		"HOME=/h", "PATH=/bin", "LANG=zh_CN.UTF-8",
		"GIT_DIR=/repo/.git", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C",
		"GIT_WORK_TREE=/wt",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("env =\n%q\nwant\n%q", got, want)
	}
	push := Repo{Dir: "/repo"}.Command(context.Background(), true, nil, "push", "origin")
	if slices.Contains(push.Env, "GIT_CONFIG_NOSYSTEM=1") || !slices.Contains(push.Env, "GIT_TERMINAL_PROMPT=0") ||
		!reflect.DeepEqual(push.Args[1:], []string{"-c", "core.fsmonitor=false", "-c", "core.hooksPath=/dev/null", "push", "origin"}) {
		t.Errorf("push command = %q %q", push.Args, push.Env)
	}
}

func TestCopyCheck(t *testing.T) {
	repo := newRepo(t)
	app := tempDir(t)
	good := copyFor(t, repo, app, 3, "fix")
	if err := good.check(); err != nil {
		t.Fatalf("good copy: %v", err)
	}
	for name, mut := range map[string]func(*Copy){
		"default branch":    func(c *Copy) { c.Branch = "main" },
		"other task branch": func(c *Copy) { c.Branch = "ar/4/fix" },
		"old branch form":   func(c *Copy) { c.Branch = "ar/3-fix" },
		"option as base":    func(c *Copy) { c.Base = "--output=/tmp/x" },
		"short base":        func(c *Copy) { c.Base = c.Base[:7] },
		"relative path":     func(c *Copy) { c.Path = "worktrees/3" },
		"path not /3":       func(c *Copy) { c.Path = filepath.Join(app, "worktrees", "4") },
		"path in the repo":  func(c *Copy) { c.Path = filepath.Join(repo, "3") },
		"objects in repo":   func(c *Copy) { c.ObjectDir = filepath.Join(repo, "objects", "3") },
		"relative repo":     func(c *Copy) { c.Repo.Dir = "repo" },
	} {
		c := good
		mut(&c)
		if err := c.Create(context.Background()); err == nil {
			t.Errorf("%s: Create succeeded", name)
		}
	}
	if exists(good.Path) || branchExists(t, repo, good.Branch) {
		t.Error("a rejected copy left a worktree or branch")
	}
}

func TestCreateFromDefaultBranch(t *testing.T) {
	repo := newRepo(t)
	main := run(t, repo, "rev-parse", "main")
	run(t, repo, "switch", "-q", "-c", "other")
	writeFile(t, filepath.Join(repo, "a.txt"), "other\n")
	run(t, repo, "commit", "-q", "-am", "other")

	c := newCopy(t, repo, tempDir(t), 3)
	if c.Base != main {
		t.Fatalf("base = %s, want main %s", c.Base, main)
	}
	if got := ai(t, c, "rev-parse", "HEAD"); got != main {
		t.Errorf("worktree HEAD = %s, want %s", got, main)
	}
	if got := ai(t, c, "symbolic-ref", "HEAD"); got != "refs/heads/ar/3/task" {
		t.Errorf("worktree branch = %s", got)
	}
	if got := readFile(t, filepath.Join(c.Path, "a.txt")); got != "1\n2\n3\n" {
		t.Errorf("a.txt = %q", got)
	}
	if got := readFile(t, filepath.Join(c.ObjectDir, "info", "alternates")); got != filepath.Join(repo, ".git", "objects")+"\n" {
		t.Errorf("alternates = %q", got)
	}
	if !exists(filepath.Join(repo, ".git", "worktrees", "3", "index")) {
		t.Error("worktree metadata is not .git/worktrees/3")
	}
	if _, err := (Repo{Dir: repo}).DefaultBranchCommit(context.Background(), "nope"); err == nil {
		t.Error("missing default branch: want error")
	}
	if err := c.Create(context.Background()); err == nil {
		t.Error("second Create: want error")
	}
}

// indexState is the worktree's own index file and its entries.
func indexState(t *testing.T, c Copy) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(c.adminDir(), "index"))
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x\n%s", sha256.Sum256(b), ai(t, c, "ls-files", "--stage"))
}

func TestStats(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()

	st, err := c.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stats{MergeCommand: "git merge ar/1/task"}); !reflect.DeepEqual(st, want) {
		t.Fatalf("fresh worktree stats = %+v, want %+v", st, want)
	}

	// Two commits: a.txt +2 -1, new b.txt +3.
	writeFile(t, filepath.Join(c.Path, "a.txt"), "1\n2x\n3\n4\n")
	ai(t, c, "commit", "-q", "-am", "edit a")
	writeFile(t, filepath.Join(c.Path, "b.txt"), "b1\nb2\nb3\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "add b")
	// Uncommitted: c.txt deleted -1, staged new s.txt +1, untracked "u 1.txt" +2.
	os.Remove(filepath.Join(c.Path, "c.txt"))
	writeFile(t, filepath.Join(c.Path, "s.txt"), "s\n")
	ai(t, c, "add", "s.txt")
	writeFile(t, filepath.Join(c.Path, "u 1.txt"), "u1\nu2\n")

	before := indexState(t, c)
	userIndex := readFile(t, filepath.Join(repo, ".git", "index"))
	st, err = c.Stats(ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{
		Commits: 2, FilesChanged: 5, Insertions: 8, Deletions: 2, Dirty: true,
		Files: []FileChange{
			{"M", "a.txt"}, {"A", "b.txt"}, {"D", "c.txt"}, {"A", "s.txt"}, {"A", "u 1.txt"},
		},
		MergeCommand: "git merge ar/1/task",
	}
	if !reflect.DeepEqual(st, want) {
		t.Errorf("stats = %+v\nwant    %+v", st, want)
	}
	if after := indexState(t, c); after != before {
		t.Errorf("worktree index changed:\nbefore %s\nafter  %s", before, after)
	}
	if readFile(t, filepath.Join(repo, ".git", "index")) != userIndex {
		t.Error("user's index changed")
	}
	if got := ai(t, c, "status", "--porcelain", "-z"); !strings.Contains(got, "?? u 1.txt\x00") {
		t.Errorf("u 1.txt no longer untracked: %q", got)
	}
}

func TestParseShortstat(t *testing.T) {
	for s, want := range map[string][3]int{
		"":                                {0, 0, 0},
		" 1 file changed, 1 insertion(+)": {1, 1, 0},
		" 1 file changed, 2 deletions(-)": {1, 0, 2},
		" 12 files changed, 340 insertions(+), 5 deletions(-)": {12, 340, 5},
	} {
		f, i, d := parseShortstat(s)
		if [3]int{f, i, d} != want {
			t.Errorf("parseShortstat(%q) = %d %d %d, want %v", s, f, i, d, want)
		}
	}
}

func TestParseNameStatus(t *testing.T) {
	got, err := parseNameStatus("M\x00a b.txt\x00D\x00d/\"q\".txt\x00T\x00l\x00")
	want := []FileChange{{"M", "a b.txt"}, {"D", `d/"q".txt`}, {"T", "l"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Errorf("got %q, %v", got, err)
	}
	if got, err := parseNameStatus(""); got != nil || err != nil {
		t.Errorf("empty: %q, %v", got, err)
	}
	if _, err := parseNameStatus("M\x00"); err == nil {
		t.Error("odd output: want error")
	}
}

// Concurrent creates on one repository, half through a symlinked path, all
// succeed because add is serialised per real repository path. The git
// passed in is a wrapper that fails when another invocation is running, so
// without the mutex the creates report an overlap.
func TestConcurrentCreate(t *testing.T) {
	repo := newRepo(t)
	link := filepath.Join(tempDir(t), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	real, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	dir := tempDir(t)
	inflight := filepath.Join(dir, "inflight")
	wrapper := filepath.Join(dir, "git")
	script := fmt.Sprintf("#!/bin/sh\nmkdir %q 2>/dev/null || { echo overlap >&2; exit 1; }\nsleep 0.1\n%q \"$@\"\nrc=$?\nrmdir %q\nexit $rc\n", inflight, real, inflight)
	if err := os.WriteFile(wrapper, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}

	app := tempDir(t)
	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		c := copyFor(t, repo, app, i+1, "par")
		c.Git = wrapper
		if i%2 == 1 {
			c.Dir = link
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			errs[i] = c.Create(context.Background())
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			t.Errorf("create %d: %v", i+1, err)
		}
	}
	lines := strings.Split(run(t, repo, "worktree", "list", "--porcelain"), "\n")
	for i := 1; i <= n; i++ {
		if !slices.Contains(lines, "branch refs/heads/"+BranchName(i, "par")) {
			t.Errorf("worktree %d missing from list", i)
		}
	}
}

// Unpushed counts the commits made after the branch was pushed: the
// walkthrough's push went out before the AI's commit, and the card said
// 已代为推送 with the commit only on the local branch.
func TestUnpushed(t *testing.T) {
	repo := newRepo(t)
	remote := filepath.Join(tempDir(t), "remote.git")
	if err := exec.Command("git", "init", "-q", "--bare", remote).Run(); err != nil {
		t.Fatal(err)
	}
	run(t, repo, "remote", "add", "origin", remote)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	if n, err := c.Unpushed(ctx, "origin"); err != nil || n != 0 {
		t.Fatalf("never pushed: %d %v", n, err)
	}
	run(t, repo, "push", "-q", "origin", "refs/heads/"+c.Branch+":refs/heads/"+c.Branch)
	if n, err := c.Unpushed(ctx, "origin"); err != nil || n != 0 {
		t.Fatalf("just pushed: %d %v", n, err)
	}
	writeFile(t, filepath.Join(c.Path, "a.txt"), "2\n")
	ai(t, c, "commit", "-q", "-am", "after the push")
	if n, err := c.Unpushed(ctx, "origin"); err != nil || n != 1 {
		t.Fatalf("one commit after the push: %d %v", n, err)
	}
	if n, err := c.Unpushed(ctx, "x..y"); err != nil || n != 0 {
		t.Fatalf("odd remote name: %d %v", n, err)
	}
}
