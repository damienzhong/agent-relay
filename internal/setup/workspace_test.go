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
	info, err := f.svc.AnalyseFolder(context.Background(), repo, false)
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
	info, err := f.svc.AnalyseFolder(ctx, one, false)
	if err != nil || info.Detected != KindGit || info.DefaultBranch != "master" || !info.Result.Passed() {
		t.Fatalf("master only: %+v %v", info, err)
	}
	both := filepath.Join(f.root, "both")
	gitInit(t, both, "main", "master")
	info, _ = f.svc.AnalyseFolder(ctx, both, false)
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
	// 「按普通文件夹处理」 and back.
	if err := f.svc.SetTreatAsPlain(ctx, id, true, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace WHERE id=? AND kind='plain' AND treat_as_plain=1 AND plain_file_count IS NOT NULL`, id); n != 1 {
		t.Fatal("treat as plain was not recorded")
	}
	if err := f.svc.SetTreatAsPlain(ctx, id, false, ""); err != nil {
		t.Fatal(err)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace WHERE id=? AND kind='git' AND default_branch='main'`, id); n != 1 {
		t.Fatal("back to git lost the branch")
	}
	// A git folder the owner wants as a plain one is measured and added as plain.
	info, _ = f.svc.AnalyseFolder(ctx, one, true)
	if info.Kind() != KindPlain || !info.Measured {
		t.Fatalf("treat as plain at add: %+v", info)
	}
}

func TestPlainFolderOverLimitRefused(t *testing.T) {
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
	info, err := f.svc.AnalyseFolder(context.Background(), big, false)
	if err != nil {
		t.Fatal(err)
	}
	if !info.TooBig || info.Result.Failure() == nil || info.Result.Failure().Code != "folder_too_large" {
		t.Fatalf("over the limit: %+v", info.Result)
	}
	if _, err := f.svc.AddFolder(context.Background(), info, "big", ""); err == nil {
		t.Fatal("a folder over the limit must not be added")
	}
}

func TestFolderChecksAndNames(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	icloud := filepath.Join(f.home, "Library", "Mobile Documents", "com~apple~CloudDocs", "notes")
	mustDir(t, icloud)
	info, err := f.svc.AnalyseFolder(ctx, icloud, false)
	if err != nil || !info.ICloud || !info.Result.Passed() {
		t.Fatalf("iCloud folder: %+v %v", info, err)
	}
	a := f.plainFolder("dup/notes")
	b := f.plainFolder("other/notes")
	ia, _ := f.svc.AnalyseFolder(ctx, a, false)
	if _, err := f.svc.AddFolder(ctx, ia, "notes", ""); err != nil {
		t.Fatal(err)
	}
	ib, _ := f.svc.AnalyseFolder(ctx, b, false)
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
	again, _ := f.svc.AnalyseFolder(ctx, a, false)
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
	ws, _ := f.svc.Workspaces(ctx)
	if len(ws) != 1 || ws[0].Name != "notes" {
		t.Fatalf("live workspaces: %+v", ws)
	}
	var lp string
	if err := f.db.QueryRow(`SELECT login_path FROM workspace WHERE id=?`, ws[0].ID).Scan(&lp); err != nil || lp != f.bin+":/usr/bin:/bin" {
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
		info, err := f.svc.AnalyseFolder(context.Background(), dir, false)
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
	info, err := f.svc.AnalyseFolder(context.Background(), dir, false)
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
