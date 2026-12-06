package worktree

import (
	"context"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// TestMain isolates git from the real user and system configuration.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "agentrelay-worktree-test-")
	if err != nil {
		panic(err)
	}
	cfg := filepath.Join(dir, "gitconfig")
	if err := os.WriteFile(cfg, []byte("[init]\n\tdefaultBranch = main\n[commit]\n\tgpgsign = false\n"), 0o600); err != nil {
		panic(err)
	}
	for k, v := range map[string]string{
		"GIT_CONFIG_GLOBAL":   cfg,
		"GIT_CONFIG_NOSYSTEM": "1",
		"GIT_AUTHOR_NAME":     "Relay Test",
		"GIT_AUTHOR_EMAIL":    "relay-test@example.invalid",
		"GIT_COMMITTER_NAME":  "Relay Test",
		"GIT_COMMITTER_EMAIL": "relay-test@example.invalid",
	} {
		os.Setenv(k, v)
	}
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func run(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.Command("git", append([]string{"-C", dir}, args...)...).CombinedOutput()
	if err != nil {
		t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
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

// newTask creates the worktree for task number under a fresh root.
func newTask(t *testing.T, repo, root string, number int) (path, branch, base string) {
	t.Helper()
	base, err := DefaultBranchCommit(context.Background(), repo, "main")
	if err != nil {
		t.Fatal(err)
	}
	path, branch = Path(root, number), BranchName(number, "task")
	if err := Create(context.Background(), repo, path, branch, base); err != nil {
		t.Fatal(err)
	}
	return path, branch, base
}

func branchExists(t *testing.T, repo, branch string) bool {
	t.Helper()
	err := exec.Command("git", "-C", repo, "rev-parse", "--verify", "--quiet", "refs/heads/"+branch).Run()
	return err == nil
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
	if got := BranchName(14, ""); got != "ar/14/task" {
		t.Errorf("got %q", got)
	}
	if got := BranchName(14, Slug("修复登录页面")); got != "ar/14/task" {
		t.Errorf("got %q", got)
	}
	if got := BranchName(7, Slug("Fix login")); got != "ar/7/fix-login" {
		t.Errorf("got %q", got)
	}
}

func TestCreateFromDefaultBranch(t *testing.T) {
	repo := newRepo(t)
	main := run(t, repo, "rev-parse", "main")
	run(t, repo, "switch", "-q", "-c", "other")
	writeFile(t, filepath.Join(repo, "a.txt"), "other\n")
	run(t, repo, "commit", "-q", "-am", "other")

	path, branch, base := newTask(t, repo, filepath.Join(tempDir(t), "worktrees"), 3)
	if base != main {
		t.Fatalf("base = %s, want main %s", base, main)
	}
	if got := run(t, path, "rev-parse", "HEAD"); got != main {
		t.Errorf("worktree HEAD = %s, want %s", got, main)
	}
	if got := run(t, path, "symbolic-ref", "HEAD"); got != "refs/heads/"+branch {
		t.Errorf("worktree branch = %s", got)
	}
	if got := readFile(t, filepath.Join(path, "a.txt")); got != "1\n2\n3\n" {
		t.Errorf("a.txt = %q", got)
	}
	if _, err := DefaultBranchCommit(context.Background(), repo, "nope"); err == nil {
		t.Error("missing default branch: want error")
	}
}

func indexState(t *testing.T, path string) string {
	t.Helper()
	idx := run(t, path, "rev-parse", "--path-format=absolute", "--git-path", "index")
	b, err := os.ReadFile(idx)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x\n%s", sha256.Sum256(b), run(t, path, "ls-files", "--stage"))
}

func TestRoundStats(t *testing.T) {
	repo := newRepo(t)
	path, branch, base := newTask(t, repo, filepath.Join(tempDir(t), "worktrees"), 1)
	ctx := context.Background()

	st, err := RoundStats(ctx, path, branch, base)
	if err != nil {
		t.Fatal(err)
	}
	if want := (Stats{MergeCommand: "git merge ar/1/task"}); st != want {
		t.Fatalf("fresh worktree stats = %+v, want %+v", st, want)
	}

	// Two commits: a.txt +2 -1, new b.txt +3.
	writeFile(t, filepath.Join(path, "a.txt"), "1\n2x\n3\n4\n")
	run(t, path, "commit", "-q", "-am", "edit a")
	writeFile(t, filepath.Join(path, "b.txt"), "b1\nb2\nb3\n")
	run(t, path, "add", "b.txt")
	run(t, path, "commit", "-q", "-m", "add b")
	// Uncommitted: c.txt +1 -1, staged new s.txt +1, untracked u.txt +2.
	writeFile(t, filepath.Join(path, "c.txt"), "y\n")
	writeFile(t, filepath.Join(path, "s.txt"), "s\n")
	run(t, path, "add", "s.txt")
	writeFile(t, filepath.Join(path, "u.txt"), "u1\nu2\n")

	before := indexState(t, path)
	st, err = RoundStats(ctx, path, branch, base)
	if err != nil {
		t.Fatal(err)
	}
	want := Stats{Commits: 2, FilesChanged: 5, Insertions: 9, Deletions: 2, Dirty: true, MergeCommand: "git merge ar/1/task"}
	if st != want {
		t.Errorf("stats = %+v, want %+v", st, want)
	}
	if after := indexState(t, path); after != before {
		t.Errorf("real index changed:\nbefore %s\nafter  %s", before, after)
	}
	if got := run(t, path, "status", "--porcelain"); !strings.Contains(got, "?? u.txt") {
		t.Errorf("u.txt no longer untracked: %q", got)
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

// Concurrent creates on one repository, half through a symlinked path, all
// succeed because add is serialised per real repository path; without the
// mutex the hook below reports an overlap.
func TestConcurrentCreate(t *testing.T) {
	repo := newRepo(t)
	link := filepath.Join(tempDir(t), "link")
	if err := os.Symlink(repo, link); err != nil {
		t.Fatal(err)
	}
	base := run(t, repo, "rev-parse", "main")
	root := filepath.Join(tempDir(t), "worktrees")
	// The post-checkout hook run by `worktree add` fails if another add is
	// inside it at the same time, so overlapping creates are detected.
	inflight := filepath.Join(tempDir(t), "inflight")
	hook := fmt.Sprintf("#!/bin/sh\nmkdir %q 2>/dev/null || { echo overlap >&2; exit 1; }\nsleep 0.1\nrmdir %q\n", inflight, inflight)
	if err := os.WriteFile(filepath.Join(repo, ".git", "hooks", "post-checkout"), []byte(hook), 0o755); err != nil {
		t.Fatal(err)
	}

	const n = 8
	var wg sync.WaitGroup
	errs := make([]error, n)
	for i := range n {
		wg.Add(1)
		go func() {
			defer wg.Done()
			r := repo
			if i%2 == 1 {
				r = link
			}
			errs[i] = Create(context.Background(), r, Path(root, i+1), BranchName(i+1, "par"), base)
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
