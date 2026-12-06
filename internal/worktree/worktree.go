// Package worktree manages the git copies AgentRelay creates for tasks in git
// workspaces: a worktree at worktrees/<n> on branch ar/<n>/<slug>, with its
// own object directory objects/<n>. It touches only the task worktree, the
// task branch, the task object directory and the task's entry in
// .git/worktrees, and copies checked task objects into the shared object
// store. The user's working directory, current branch and uncommitted
// changes are left alone. Nothing here pushes.
//
// The worktree, its .git file, .git/worktrees/<n>/, the branch directory and
// the object directory are writable by the AI, and AgentRelay runs git
// outside the sandbox. So every git call names the repository itself
// (GIT_DIR from the database), disables fsmonitor and hooks, ignores system
// config and inherited GIT_* variables and never uses the repository's own
// index; and paths in the AI's range are checked with lstat before use.
package worktree

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
)

// Repo is a git workspace as recorded in the database.
type Repo struct {
	Dir string // workspace real path; GIT_DIR is Dir/.git
	Git string // git executable; empty means DefaultGit
}

// Copy is one task's git copy. Every field comes from the database and the
// application data directory, never from the worktree.
type Copy struct {
	Repo
	Number    int
	Path      string // <app data>/worktrees/<n>
	Branch    string // ar/<n>/<slug>
	Base      string // task.base_commit
	ObjectDir string // <app data>/objects/<n>
}

var (
	branchRE = regexp.MustCompile(`^ar/[1-9][0-9]*/[a-z0-9][a-z0-9-]*$`)
	hashRE   = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)
)

// check validates the fields before any of them reaches git or a removal:
// task directories end in /<n> and stay clear of the workspace, the branch
// is this task's, the base is a full hash.
func (c Copy) check() error {
	if err := c.Repo.check(); err != nil {
		return err
	}
	n := strconv.Itoa(c.Number)
	if c.Number <= 0 {
		return fmt.Errorf("worktree: bad task number %d", c.Number)
	}
	if !branchRE.MatchString(c.Branch) || !strings.HasPrefix(c.Branch, "ar/"+n+"/") {
		return fmt.Errorf("worktree: branch %q is not ar/%s/<slug>", c.Branch, n)
	}
	if !hashRE.MatchString(c.Base) {
		return fmt.Errorf("worktree: base %q is not a commit hash", c.Base)
	}
	for _, p := range []string{c.Path, c.ObjectDir} {
		if err := c.checkTaskDir(p); err != nil {
			return err
		}
	}
	return nil
}

// checkTaskDir requires an absolute <root>/<n> outside the workspace.
func (c Copy) checkTaskDir(p string) error {
	if !filepath.IsAbs(p) || filepath.Base(p) != strconv.Itoa(c.Number) {
		return fmt.Errorf("worktree: task directory %q is not an absolute .../%d", p, c.Number)
	}
	if within(p, c.Dir) || within(c.Dir, p) {
		return fmt.Errorf("worktree: task directory %q overlaps the workspace %q", p, c.Dir)
	}
	return nil
}

// within reports whether p is dir or inside it.
func within(p, dir string) bool {
	rel, err := filepath.Rel(dir, p)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

func (c Copy) adminDir() string {
	return filepath.Join(c.gitDir(), "worktrees", strconv.Itoa(c.Number))
}

var asciiWord = regexp.MustCompile(`[A-Za-z0-9]+`)

const (
	slugMaxWords = 3
	slugMaxLen   = 24
)

// Slug derives the branch description from a message: the first three ASCII
// words, lowercased and joined by hyphens, at most 24 characters. It returns
// "" when the message has no ASCII words.
func Slug(message string) string {
	words := asciiWord.FindAllString(message, slugMaxWords)
	s := strings.ToLower(strings.Join(words, "-"))
	if len(s) > slugMaxLen {
		s = s[:slugMaxLen]
	}
	return strings.TrimRight(s, "-")
}

// BranchName returns ar/<number>/<slug>, or ar/<number>/task when slug is
// empty: the sandboxes open the directory refs/heads/ar/<number>/, so the
// branch is always a file inside it.
func BranchName(number int, slug string) string {
	if slug == "" {
		slug = "task"
	}
	return "ar/" + strconv.Itoa(number) + "/" + slug
}

// Path returns the worktree path for a task number under root.
func Path(root string, number int) string {
	return filepath.Join(root, strconv.Itoa(number))
}

// MergeCommand is run in the workspace directory on the default branch.
func MergeCommand(branch string) string {
	return "git merge " + branch
}

// repoLocks serialises worktree add and removal per repository real path.
var repoLocks sync.Map // string -> *sync.Mutex

func lockRepo(repo string) (unlock func(), err error) {
	real, err := filepath.EvalSymlinks(repo)
	if err != nil {
		return nil, err
	}
	m, _ := repoLocks.LoadOrStore(real, new(sync.Mutex))
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock, nil
}

// DefaultBranchCommit returns the commit the local default branch points at.
func (r Repo) DefaultBranchCommit(ctx context.Context, branch string) (string, error) {
	if err := r.check(); err != nil {
		return "", err
	}
	return r.repoGit(ctx, "rev-parse", "--verify", "refs/heads/"+branch+"^{commit}")
}

// ErrBranchGone means the task branch no longer exists, so its worktree
// cannot be rebuilt.
var ErrBranchGone = errors.New("worktree: branch does not exist")

// ErrUnsafePath means a path in the AI's writable range is a symlink, has
// the wrong type, or the task ref is symbolic. Following it would let git,
// run outside the sandbox, read or write elsewhere (for example move the
// default branch through a symlinked ref directory).
var ErrUnsafePath = errors.New("worktree: unsafe path in the task's writable range")

func unsafe(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafePath, fmt.Sprintf(format, a...))
}

// lstatType returns nil when p is missing or, without following a final
// symlink, is a directory (dir) or a regular file (!dir).
func lstatType(p string, dir bool) error {
	fi, err := os.Lstat(p)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if dir && fi.IsDir() || !dir && fi.Mode().IsRegular() {
		return nil
	}
	return unsafe("%s has type %v", p, fi.Mode().Type())
}

// checkPaths checks the task's paths in the AI's writable range before git
// uses them: the worktree, its .git/worktrees entry, the object directory
// and every component of the branch's ref and reflog paths. A loose ref
// must hold a hash, not "ref: ...".
func (c Copy) checkPaths() error {
	if err := lstatType(c.Path, true); err != nil {
		return err
	}
	if err := lstatType(c.ObjectDir, true); err != nil {
		return err
	}
	if err := c.checkAdminDir(); err != nil {
		return err
	}
	for _, prefix := range []string{"refs/heads/", "logs/refs/heads/"} {
		parts := strings.Split(prefix+c.Branch, "/")
		p := c.gitDir()
		for i, part := range parts {
			p = filepath.Join(p, part)
			if err := lstatType(p, i < len(parts)-1); err != nil {
				return err
			}
		}
	}
	ref := filepath.Join(c.gitDir(), "refs", "heads", filepath.FromSlash(c.Branch))
	b, err := readRegular(ref)
	if errors.Is(err, fs.ErrNotExist) {
		return nil // packed, or gone
	}
	if err != nil {
		return err
	}
	if !hashRE.MatchString(strings.TrimSpace(string(b))) {
		return unsafe("%s is not a plain ref", ref)
	}
	return nil
}

// checkAdminDir requires .git/worktrees/<n> to be missing or a directory. A
// symlink there is removed (only the link) before reporting it, because
// `git worktree prune`, which the user's own git gc runs, deletes the
// contents of the directory such a link points to.
func (c Copy) checkAdminDir() error {
	admin := c.adminDir()
	err := lstatType(admin, true)
	if errors.Is(err, ErrUnsafePath) {
		if fi, lerr := os.Lstat(admin); lerr == nil && fi.Mode()&fs.ModeSymlink != 0 {
			if rerr := os.Remove(admin); rerr != nil {
				return errors.Join(err, rerr)
			}
		}
	}
	return err
}

// readRegular reads a regular file without following a final symlink and
// without blocking on a FIFO.
func readRegular(p string) ([]byte, error) {
	f, err := os.OpenFile(p, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		if errors.Is(err, syscall.ELOOP) {
			return nil, unsafe("%s is a symlink", p)
		}
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, unsafe("%s has type %v", p, fi.Mode().Type())
	}
	return io.ReadAll(f)
}

// tip returns the commit the task branch points at.
func (c Copy) tip(ctx context.Context) (string, error) {
	out, err := c.objectGit(ctx, gitTimeout, "rev-parse", "--verify", "--quiet", "refs/heads/"+c.Branch)
	if exitCode(err) == 1 {
		return "", fmt.Errorf("%w: %s", ErrBranchGone, c.Branch)
	}
	return out, err
}

// PrepareObjects creates the task's object directory with info/alternates
// naming the repository's object store. Create and Restore call it, and so
// does every operation that reads objects, because the AI can rewrite the
// file.
func (c Copy) PrepareObjects() error {
	if err := c.check(); err != nil {
		return err
	}
	return c.prepareObjects()
}

func (c Copy) prepareObjects() error {
	if err := lstatType(c.ObjectDir, true); err != nil {
		return err
	}
	info := filepath.Join(c.ObjectDir, "info")
	if err := lstatType(info, true); err != nil {
		if !errors.Is(err, ErrUnsafePath) {
			return err
		}
		if err := os.Remove(info); err != nil { // a planted link or file
			return err
		}
	}
	if err := os.MkdirAll(info, 0o700); err != nil {
		return err
	}
	want := []byte(filepath.Join(c.gitDir(), "objects") + "\n")
	alt := filepath.Join(info, "alternates")
	if b, err := readRegular(alt); err == nil && string(b) == string(want) {
		return nil
	}
	return writeReplace(alt, want)
}

// writeReplace writes data to a new file next to p and renames it over p,
// which replaces a symlink at p instead of following it.
func writeReplace(p string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(p), ".agentrelay-*")
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(f.Name(), p)
	}
	if err != nil {
		os.Remove(f.Name())
	}
	return err
}

// Create prepares the task's object directory and adds the worktree at Path
// on a new branch starting at Base. Its metadata must come out as
// .git/worktrees/<n>, the directory the sandboxes open, so an existing entry
// of that name is an error.
func (c Copy) Create(ctx context.Context) error {
	if err := c.check(); err != nil {
		return err
	}
	unlock, err := lockRepo(c.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := c.prepareObjects(); err != nil {
		return err
	}
	if _, err := os.Lstat(c.adminDir()); err == nil {
		return fmt.Errorf("worktree: %s already exists", c.adminDir())
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	return c.worktreeAdd(ctx, "-b", c.Branch, c.Path, c.Base)
}

// Restore makes sure the worktree exists at Path. An existing directory is
// used as is; a missing one is rebuilt from the branch with
// `git worktree add <path> <branch>`, after dropping the stale
// .git/worktrees/<n> entry and recreating the object directory if cleanup
// removed it. It returns ErrBranchGone when the branch no longer exists.
func (c Copy) Restore(ctx context.Context) error {
	if err := c.check(); err != nil {
		return err
	}
	unlock, err := lockRepo(c.Dir)
	if err != nil {
		return err
	}
	defer unlock()
	if err := c.checkPaths(); err != nil {
		return err
	}
	if _, err := os.Lstat(c.Path); err == nil {
		return nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err := c.prepareObjects(); err != nil {
		return err
	}
	if _, err := c.tip(ctx); err != nil {
		return err
	}
	if err := c.dropAdminDir(); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(c.Path), 0o700); err != nil {
		return err
	}
	return c.worktreeAdd(ctx, c.Path, c.Branch)
}

// dropAdminDir removes .git/worktrees/<n> once the worktree directory is
// gone: what `git worktree prune` does, for this one entry. prune itself is
// never run: it visits every task's entry, and for an entry that is a
// symlink it deletes the contents of the directory the link points to
// (git 2.50.1, see verification/task-4-v4.md). An entry still registered to
// a directory that exists is left alone and reported.
func (c Copy) dropAdminDir() error {
	if _, err := os.Lstat(c.Path); err == nil {
		return fmt.Errorf("worktree: %s still exists", c.Path)
	}
	admin := c.adminDir()
	if b, err := readRegular(filepath.Join(admin, "gitdir")); err == nil {
		wt := filepath.Dir(strings.TrimSpace(string(b)))
		if !filepath.IsAbs(wt) {
			wt = filepath.Join(admin, wt)
		}
		if _, err := os.Lstat(wt); err == nil {
			return fmt.Errorf("worktree: %s is registered to %s, which exists", admin, wt)
		}
	}
	return os.RemoveAll(admin) // removes a symlink itself, never its target
}
