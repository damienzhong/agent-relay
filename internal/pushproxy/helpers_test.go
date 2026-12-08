package pushproxy

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/gitrepo"
	"agentrelay/internal/policy"
	"agentrelay/internal/store"
	"agentrelay/internal/task"
)

// TestMain isolates git and gh from the real user: HOME is a temporary
// directory with its own .gitconfig, inherited GIT_* variables and gh
// tokens are cleared. The tests' own git ignores the system config; the
// proxy's push reads it, as in production (task 1, P16), but every remote
// is a local bare repository, so no credential helper runs. gh is always a
// fake script or absent from the PATH the tests pass.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "agentrelay-pushproxy-test-")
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
		if k, _, _ := strings.Cut(kv, "="); strings.HasPrefix(k, "GIT_") || strings.HasPrefix(k, "GH_") || k == "GITHUB_TOKEN" {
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

var realGit = func() string {
	p, err := exec.LookPath("git")
	if err != nil {
		panic(err)
	}
	return p
}()

// git runs plain git in dir, the way the user would.
func git(t *testing.T, dir string, args ...string) string {
	t.Helper()
	return gitEnv(t, nil, dir, args...)
}

func gitEnv(t *testing.T, env []string, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command(realGit, append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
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
	if err != nil && !os.IsNotExist(err) {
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

func script(t *testing.T, path, body string) string {
	t.Helper()
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatal(err)
	}
	return path
}

// waitFor polls until path exists.
func waitFor(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(60 * time.Second); time.Now().Before(deadline); time.Sleep(20 * time.Millisecond) {
		if exists(path) {
			return
		}
	}
	t.Fatalf("%s did not appear", path)
}

// fixture is one Codex task of a synthetic setup whose push was approved:
// its round is running with that approval as the grant. The workspace repo
// has main and other, pushed to the bare remote origin; the task's
// worktree has an AI commit whose objects are only in the task object
// directory. git goes through a wrapper that records its arguments (and
// the environment of pushes) and execs the real git.
type fixture struct {
	ctx    context.Context
	dbPath string
	db     *sql.DB
	store  *task.Store
	in     task.Intake
	grant  int64
	repo   string
	bare   string
	app    string
	ws     gitrepo.Repo // the workspace, through the git wrapper
	branch string       // checked out in the workspace, with the AI's commit
	base   string       // main's commit
	aiTip  string
	wrap   string // the wrapper's directory: args, push-env and mode files
	noGH   string // a PATH without gh
	proxy  *Proxy
}

var fixedNow = time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{ctx: context.Background()}
	root := tempDir(t)
	f.dbPath = filepath.Join(root, "relay.db")
	f.db, f.store = openStore(t, f.dbPath)
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
			VALUES (2, 'dingtalk', 'dingtalk', 'ding_test', 'kc-ding', 'staff_test', 'cid_test', 0)`,
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at)
			VALUES (1, 'codex', 'repo', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch, added_at)
			VALUES (1, 0, '/synthetic/repo', 'git', 'main', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
			VALUES (2, 'codex', '/synthetic/codex', '0.174.0', '/synthetic/codex-home', 'passed', 'passed', 'passed', 0)`,
		`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
			VALUES (2, 2, 2, 1, 'verified', 'active', 0)`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	var err error
	f.in, err = f.store.Submit(f.ctx, task.MessageInput{DedupKey: "im:synthetic:1", BindingID: 2, Prompt: "synthetic prompt", ForceNew: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.Claim(f.ctx, f.in.RunID, 4242, fixedNow); err != nil {
		t.Fatal(err)
	}
	f.grant = f.approve(t, f.store, f.in.RunID)

	f.repo = filepath.Join(root, "repo")
	git(t, root, "init", "-q", f.repo)
	writeFile(t, filepath.Join(f.repo, "a.txt"), "1\n2\n3\n")
	git(t, f.repo, "add", "a.txt")
	git(t, f.repo, "commit", "-q", "-m", "init")
	git(t, f.repo, "branch", "other")
	f.bare = filepath.Join(root, "remote.git")
	git(t, root, "init", "-q", "--bare", f.bare)
	git(t, f.repo, "remote", "add", "origin", f.bare)
	git(t, f.repo, "push", "-q", "origin", "main", "other")

	f.app = filepath.Join(root, "app")
	// The owner works on fix-login; the AI committed there, in the
	// workspace itself.
	f.base = git(t, f.repo, "rev-parse", "main")
	f.branch = "fix-login"
	git(t, f.repo, "checkout", "-q", "-b", f.branch)
	writeFile(t, filepath.Join(f.repo, "login.txt"), "fixed\n")
	f.ai(t, "add", "login.txt")
	f.ai(t, "commit", "-q", "-m", "fix login")
	f.aiTip = f.ai(t, "rev-parse", "HEAD")
	f.ws = gitrepo.Repo{Dir: f.repo}
	f.wrap = filepath.Join(root, "wrap")
	if err := os.Mkdir(f.wrap, 0o755); err != nil {
		t.Fatal(err)
	}
	f.ws.Git = script(t, filepath.Join(f.wrap, "git"), fmt.Sprintf(`w=%q
{ printf '\036'; for a in "$@"; do printf '%%s\0' "$a"; done; } >> "$w/args"
case " $* " in
*" push "*)
	/usr/bin/env | /usr/bin/grep -E '^(GIT_|SSH_ASKPASS)' | /usr/bin/sort > "$w/push-env"
	if [ -e "$w/hang-push" ]; then echo $$ > "$w/hang.pid"; exec sleep 600; fi
	if [ -e "$w/block-after-push" ]; then %q "$@"; : > "$w/pushed"; while :; do sleep 1; done; fi;;
esac
exec %q "$@"
`, f.wrap, realGit, realGit))
	f.noGH = filepath.Join(root, "bin-without-gh")
	if err := os.Mkdir(f.noGH, 0o755); err != nil {
		t.Fatal(err)
	}
	f.proxy = &Proxy{Store: f.store}
	return f
}

func openStore(t *testing.T, path string) (*sql.DB, *task.Store) {
	t.Helper()
	db, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return db, task.New(db, func() time.Time { return fixedNow })
}

// approve asks for the push on a running run and approves it: the round's
// grant.
func (f *fixture) approve(t *testing.T, s *task.Store, runID int64) int64 {
	t.Helper()
	r, err := s.RequestApproval(f.ctx, task.ApprovalInput{RunID: runID, RuleID: policy.RulePush, Summary: "git push", Proxied: true})
	if err != nil || r.ApprovalID == 0 || r.Granted {
		t.Fatalf("request approval: %+v, %v", r, err)
	}
	if _, err := s.Decide(f.ctx, task.DecideInput{ApprovalID: r.ApprovalID, Decision: task.Approved, Source: task.SourceButton}); err != nil {
		t.Fatal(err)
	}
	return r.ApprovalID
}

// ai runs git in the worktree the way the executors do: discovered through
// the worktree's .git file, with the task's object directory.
func (f *fixture) ai(t *testing.T, args ...string) string {
	t.Helper()
	return gitEnv(t, nil, f.repo, args...)
}

func (f *fixture) request(kind policy.ProxyKind, remote string) Request {
	return Request{ApprovalID: f.grant, Kind: kind, Remote: remote, Repo: f.ws, Number: f.in.Number, DefaultBranch: "main", PATH: f.noGH}
}

func (f *fixture) run(t *testing.T, req Request) Result {
	t.Helper()
	res, err := f.proxy.Run(f.ctx, req)
	if err != nil {
		t.Fatalf("Run: %v (result %+v)", err, res)
	}
	return res
}

// gitCalls returns the argument lists the wrapper saw.
func (f *fixture) gitCalls(t *testing.T) [][]string {
	t.Helper()
	var calls [][]string
	for _, rec := range strings.Split(readFile(t, filepath.Join(f.wrap, "args")), "\x1e") {
		if rec != "" {
			calls = append(calls, strings.Split(strings.TrimSuffix(rec, "\x00"), "\x00"))
		}
	}
	return calls
}

// pushCalls returns the git calls that pushed.
func (f *fixture) pushCalls(t *testing.T) [][]string {
	t.Helper()
	var out [][]string
	for _, c := range f.gitCalls(t) {
		if slices.Contains(c, "push") {
			out = append(out, c)
		}
	}
	return out
}

// refs lists a repository's refs with their commits.
func refs(t *testing.T, repo string) map[string]string {
	t.Helper()
	out := map[string]string{}
	for _, line := range strings.Split(git(t, repo, "for-each-ref", "--format=%(refname) %(objectname)"), "\n") {
		if name, obj, ok := strings.Cut(line, " "); ok {
			out[name] = obj
		}
	}
	return out
}

// proxyRows lists proxy_action rows as "state/result".
func (f *fixture) proxyRows(t *testing.T) []string {
	t.Helper()
	return f.column(t, `SELECT state || '/' || result FROM proxy_action ORDER BY id`)
}

func (f *fixture) column(t *testing.T, query string) []string {
	t.Helper()
	rows, err := f.db.Query(query)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []string
	for rows.Next() {
		var s string
		if err := rows.Scan(&s); err != nil {
			t.Fatal(err)
		}
		out = append(out, s)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

// audits lists proxy_executed audit rows as "target/decision".
func (f *fixture) audits(t *testing.T) []string {
	t.Helper()
	return f.column(t, `SELECT target || '/' || decision FROM audit_event WHERE event_type='proxy_executed' ORDER BY id`)
}

// githubRemote makes origin look like github.com/synthetic/repo while
// pushes still go to the local bare repository (pushInsteadOf).
func (f *fixture) githubRemote(t *testing.T) {
	t.Helper()
	const url = "https://github.com/synthetic/repo.git"
	git(t, f.repo, "remote", "set-url", "origin", url)
	git(t, f.repo, "config", "url."+f.bare+".pushInsteadOf", url)
}

// fakeGH writes a gh that records each call (arguments, working directory,
// GIT_*, GH_* and PATH), runs git status in its working directory as gh pr
// create does, answers auth status from the logged-in file and pr create
// with a PR URL, or an error when the fail file exists. It returns gh's
// directory, to be used as the recorded PATH.
func fakeGH(t *testing.T) string {
	t.Helper()
	dir := tempDir(t)
	script(t, filepath.Join(dir, "gh"), fmt.Sprintf(`d=%q
{ printf '\036'; for a in "$@"; do printf '%%s\0' "$a"; done; } >> "$d/args.log"
{ echo "CWD $(pwd)"; /usr/bin/env | /usr/bin/grep -E '^(GIT_|GH_|PATH=)' | /usr/bin/sort; } >> "$d/env.log"
%q status --porcelain > /dev/null 2>&1
case "$1 $2" in
"auth status")
	[ -e "$d/logged-in" ] && exit 0
	echo "You are not logged into any GitHub hosts. To log in, run: gh auth login" >&2; exit 1;;
"pr create")
	if [ -e "$d/fail" ]; then
		echo 'a pull request for branch "x" into branch "main" already exists:' >&2
		echo 'https://github.com/synthetic/repo/pull/3' >&2; exit 1
	fi
	echo "https://github.com/synthetic/repo/pull/7"; exit 0;;
esac
exit 2
`, dir, realGit))
	return dir
}

func ghCalls(t *testing.T, dir string) [][]string {
	t.Helper()
	var calls [][]string
	for _, rec := range strings.Split(readFile(t, filepath.Join(dir, "args.log")), "\x1e") {
		if rec != "" {
			calls = append(calls, strings.Split(strings.TrimSuffix(rec, "\x00"), "\x00"))
		}
	}
	return calls
}

// marker returns a script that appends to a marker file when run, and the
// marker's path.
func marker(t *testing.T) (scriptPath, markerPath string) {
	t.Helper()
	dir := tempDir(t)
	markerPath = filepath.Join(dir, "marker")
	return script(t, filepath.Join(dir, "evil.sh"), fmt.Sprintf("echo ran >> %q\nexit 0\n", markerPath)), markerPath
}
