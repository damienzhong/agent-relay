package setup

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// observer records every program setup starts for its own checks.
type observer struct {
	mu    sync.Mutex
	paths []string
}

func (o *observer) see(p string) { o.mu.Lock(); o.paths = append(o.paths, p); o.mu.Unlock() }

func (o *observer) list() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.paths...)
}

func gitInit(t *testing.T, dir string, branches ...string) {
	t.Helper()
	mustDir(t, dir)
	run := func(args ...string) {
		cmd := exec.Command("/usr/bin/git", args...)
		cmd.Dir = dir
		cmd.Env = []string{"HOME=" + dir, "PATH=/usr/bin:/bin", "GIT_CONFIG_NOSYSTEM=1"}
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	run("init", "-q", "-b", branches[0])
	os.WriteFile(filepath.Join(dir, "README"), []byte("synthetic\n"), 0o600)
	run("add", "-A")
	run("-c", "user.name=probe", "-c", "user.email=probe@example.invalid", "commit", "-qm", "init")
	for _, b := range branches[1:] {
		run("branch", b)
	}
}

// Without the command line developer tools (xcode-select -p fails) and no
// other git in the recorded PATH, a git folder counts as plain and
// /usr/bin/git, whose shim opens an install dialog, is never started.
func TestGitDetectionNeverStartsUsrBinGit(t *testing.T) {
	f := newFixture(t)
	repo := filepath.Join(f.root, "repo")
	gitInit(t, repo, "main")
	// A PATH entry whose git is the shim itself must be skipped too.
	shim := filepath.Join(f.root, "shim")
	mustDir(t, shim)
	if err := os.Symlink("/usr/bin/git", filepath.Join(shim, "git")); err != nil {
		t.Fatal(err)
	}
	writeScript(t, filepath.Join(f.bin, "fakesh"), "PATH="+shim+":/usr/bin:/bin; export PATH\neval \"$2\"\n")
	o := &observer{}
	f.svc.observe = o.see
	if _, err := f.svc.recordLoginShell(context.Background()); err != nil {
		t.Fatal(err)
	}
	info, err := f.svc.AnalyseFolder(context.Background(), repo, Kiro, 0)
	if err != nil {
		t.Fatal(err)
	}
	if info.Detected != KindPlain || !info.GitMissing || info.Kind() != KindPlain {
		t.Fatalf("folder without a usable git: %+v", info)
	}
	seen := o.list()
	if len(seen) != 1 || seen[0] != f.cfg.XcodeSelect {
		t.Fatalf("programs started: %v (want only xcode-select)", seen)
	}
	for _, p := range seen {
		if real, _ := filepath.EvalSymlinks(p); real == "/usr/bin/git" || strings.HasSuffix(p, "/git") {
			t.Fatalf("started %s", p)
		}
	}
}

// With the developer tools, a work tree root is a git workspace; main or
// master alone is the default branch, both need the owner's choice.
func TestGitWorkspaceAndDefaultBranch(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.cfg.XcodeSelect = filepath.Join(f.bin, "xcode-select-ok") })
	ctx := context.Background()
	one := filepath.Join(f.root, "one")
	gitInit(t, one, "master", "feature")
	info, err := f.svc.AnalyseFolder(ctx, one, Kiro, 0)
	if err != nil || info.Detected != KindGit || info.DefaultBranch != "master" || !info.Result.Passed() {
		t.Fatalf("master only: %+v %v", info, err)
	}
	both := filepath.Join(f.root, "both")
	gitInit(t, both, "main", "master")
	info, _ = f.svc.AnalyseFolder(ctx, both, Kiro, 0)
	if info.Detected != KindGit || info.DefaultBranch != "" || len(info.Branches) != 2 {
		t.Fatalf("main and master: %+v", info)
	}
	if _, err := f.svc.AddFolder(ctx, info, "both", ""); err == nil {
		t.Fatal("adding without choosing a default branch must be refused")
	}
	id, err := f.svc.AddFolder(ctx, info, "both", "main")
	if err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace w JOIN workspace_root r ON r.workspace_id = w.id
		WHERE w.id=? AND w.executor='kiro' AND r.ordinal=0 AND r.kind='git' AND r.default_branch='main'`, id); n != 1 {
		t.Fatal("the git workspace was not recorded")
	}
}

// Tasks work in the folder itself, so a big folder is fine: there is no
// size limit and nothing is measured (task 23).
func TestBigFolderAccepted(t *testing.T) {
	f := newFixture(t)
	big := filepath.Join(f.root, "big")
	mustDir(t, big)
	fh, err := os.Create(filepath.Join(big, "sparse.bin"))
	if err != nil {
		t.Fatal(err)
	}
	// A sparse file: 5GB plus one byte of size without the disk space.
	if err := fh.Truncate(5_000_000_001); err != nil {
		t.Fatal(err)
	}
	fh.Close()
	info, err := f.svc.AnalyseFolder(context.Background(), big, Kiro, 0)
	if err != nil || !info.Result.Passed() {
		t.Fatalf("a big folder: %+v %v", info.Result, err)
	}
	if _, err := f.svc.AddFolder(context.Background(), info, "big", ""); err != nil {
		t.Fatal(err)
	}
}

func TestFolderChecksAndNames(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	icloud := filepath.Join(f.home, "Library", "Mobile Documents", "com~apple~CloudDocs", "notes")
	mustDir(t, icloud)
	info, err := f.svc.AnalyseFolder(ctx, icloud, Kiro, 0)
	if err != nil || !info.ICloud || !info.Result.Passed() {
		t.Fatalf("iCloud folder: %+v %v", info, err)
	}
	a := f.plainFolder("dup/notes")
	b := f.plainFolder("other/notes")
	ia, _ := f.svc.AnalyseFolder(ctx, a, Kiro, 0)
	if _, err := f.svc.AddFolder(ctx, ia, "notes", ""); err != nil {
		t.Fatal(err)
	}
	ib, _ := f.svc.AnalyseFolder(ctx, b, Kiro, 0)
	if !ib.Taken {
		t.Fatal("the same name must be reported as taken")
	}
	if _, err := f.svc.AddFolder(ctx, ib, "Notes", ""); err == nil {
		t.Fatal("a name taken (ignoring case) must be refused")
	}
	idB, err := f.svc.AddFolder(ctx, ib, "notes-2", "")
	if err != nil {
		t.Fatal(err)
	}
	again, _ := f.svc.AnalyseFolder(ctx, a, Kiro, 0)
	if !again.Duplicate {
		t.Fatal("a folder added twice must be reported")
	}
	if err := f.svc.RenameWorkspace(ctx, idB, "notes"); err == nil {
		t.Fatal("renaming to a taken name must be refused")
	}
	if err := f.svc.RenameWorkspace(ctx, idB, "archive"); err != nil {
		t.Fatal(err)
	}
	// Removing only marks: the row stays with removed_at, the folder stays.
	if err := f.svc.RemoveWorkspace(ctx, idB); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace WHERE id=? AND removed_at IS NOT NULL`, idB); n != 1 {
		t.Fatal("remove must only mark the workspace")
	}
	if _, err := os.Stat(b); err != nil {
		t.Fatal("remove touched the folder")
	}
	ws, _ := f.svc.Workspaces(ctx, Kiro)
	if len(ws) != 1 || ws[0].Name != "notes" {
		t.Fatalf("live workspaces: %+v", ws)
	}
	var lp string
	if err := f.db.QueryRow(`SELECT login_path FROM workspace_root WHERE workspace_id=?`, ws[0].ID).Scan(&lp); err != nil || lp != f.bin+":/usr/bin:/bin" {
		t.Fatalf("login PATH on the workspace: %q %v", lp, err)
	}
}

// A folder the owner cannot open says so; a folder they can read but not
// write says that (the walkthrough picked a chmod 000 folder and was told
// it could not be written, which suggests a read-only disk).
func TestUnreadableFolderSaysItCannotBeOpened(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newFixture(t)
	for mode, code := range map[os.FileMode]string{0o000: "folder_not_readable", 0o500: "folder_not_writable"} {
		dir := f.plainFolder(fmt.Sprintf("locked-%o", mode))
		if err := os.Chmod(dir, mode); err != nil {
			t.Fatal(err)
		}
		info, err := f.svc.AnalyseFolder(context.Background(), dir, Kiro, 0)
		os.Chmod(dir, 0o700)
		if err != nil {
			t.Fatal(err)
		}
		fl := withFixes(info.Result, "").Failure()
		if fl == nil || fl.Code != code || fl.Fix == nil || fl.Fix.Title == "" || fl.Fix.Text == "" {
			t.Fatalf("mode %o: want %s with a reason and what to do, got %+v", mode, code, info.Result)
		}
	}
}

// The background reads the folder itself; a refusal points at System
// Settings.
func TestFolderBackgroundAccessDenied(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root reads everything")
	}
	f := newFixture(t)
	dir := f.plainFolder("locked")
	secret := filepath.Join(dir, "notes.txt")
	if err := os.Chmod(secret, 0o200); err != nil {
		t.Fatal(err)
	}
	defer os.Chmod(secret, 0o600)
	info, err := f.svc.AnalyseFolder(context.Background(), dir, Kiro, 0)
	if err != nil {
		t.Fatal(err)
	}
	r := withFixes(info.Result, "")
	fl := r.Failure()
	if fl == nil || fl.Code != "folder_access_denied" || fl.Fix == nil || fl.Fix.Action != "open_files_settings" {
		t.Fatalf("result: %+v", r)
	}
	f.do(ActionRequest{Action: "act", Step: stepPick, Value: "open_files_settings"})
	if len(f.gui.panes) != 1 || f.gui.panes[0] != PaneFilesAndFolders {
		t.Fatalf("panes opened: %v", f.gui.panes)
	}
}

// R2.4: Kiro and Codex have separate workspace lists; each may add the
// same folder once; a Kiro workspace takes more folders (each with its
// own kind) and keeps at least one; a Codex workspace has exactly one.
func TestWorkspacesPerExecutorAndFolders(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.cfg.XcodeSelect = filepath.Join(f.bin, "xcode-select-ok") })
	ctx := context.Background()
	api := filepath.Join(f.root, "api")
	gitInit(t, api, "main")
	web := f.plainFolder("web")
	add := func(path, exec string, into int64, name string) (int64, error) {
		t.Helper()
		info, err := f.svc.AnalyseFolder(ctx, path, exec, into)
		if err != nil {
			t.Fatal(err)
		}
		return f.svc.AddFolder(ctx, info, name, "")
	}
	kiro, err := add(api, Kiro, 0, "app")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(web, Kiro, kiro, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := add(web, Kiro, 0, "web"); err == nil {
		t.Fatal("a folder already in a Kiro workspace was added to another Kiro workspace")
	}
	info, _ := f.svc.AnalyseFolder(ctx, web, Kiro, 0)
	if !info.Duplicate {
		t.Fatal("the duplicate is not reported")
	}
	codex, err := add(api, Codex, 0, "app") // the same folder and name for Codex
	if err != nil {
		t.Fatal(err)
	}
	if _, err := add(web, Codex, codex, ""); err == nil {
		t.Fatal("a second folder in a Codex workspace")
	}
	ks, _ := f.svc.Workspaces(ctx, Kiro)
	cs, _ := f.svc.Workspaces(ctx, Codex)
	if len(ks) != 1 || len(ks[0].Folders) != 2 || ks[0].Folders[0].Path != api || ks[0].Folders[0].Kind != KindGit ||
		ks[0].Folders[0].DefaultBranch != "main" || ks[0].Folders[1].Path != web || ks[0].Folders[1].Kind != KindPlain {
		t.Fatalf("kiro workspaces %+v", ks)
	}
	if len(cs) != 1 || cs[0].ID != codex || len(cs[0].Folders) != 1 {
		t.Fatalf("codex workspaces %+v", cs)
	}
	if err := f.svc.RemoveFolder(ctx, codex, cs[0].Folders[0].ID); err == nil {
		t.Fatal("the last folder of a workspace was removed")
	}
	if err := f.svc.RemoveFolder(ctx, kiro, ks[0].Folders[0].ID); err != nil {
		t.Fatal(err)
	}
	ks, _ = f.svc.Workspaces(ctx, Kiro)
	if len(ks[0].Folders) != 1 || ks[0].Folders[0].Path != web {
		t.Fatalf("after removing the first folder %+v", ks)
	}
	if err := f.svc.RemoveFolder(ctx, kiro, ks[0].Folders[0].ID); err == nil {
		t.Fatal("the last Kiro folder was removed")
	}
	if _, err := os.Stat(api); err != nil {
		t.Fatal("removing a folder touched it")
	}
	// The removed folder can be added again, after the others.
	if _, err := add(api, Kiro, kiro, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT MAX(ordinal) FROM workspace_root WHERE workspace_id=?`, kiro); n != 2 {
		t.Fatalf("ordinal of the folder added again: %d", n)
	}
	if err := f.svc.RenameWorkspace(ctx, codex, "app"); err != nil {
		t.Fatal(err) // its own name; the Kiro workspace of that name does not count
	}
}
