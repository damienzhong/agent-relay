// Package worktree manages the git worktrees and branches AgentRelay creates
// for tasks. It only ever touches the task worktree, the task branch and the
// repository's worktree metadata; the user's working directory, current
// branch and uncommitted changes are left alone. Nothing here pushes.
package worktree

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// gitTimeout bounds every git invocation in addition to the caller's context.
const gitTimeout = 2 * time.Minute

// git runs `git -C dir args...` and returns trimmed stdout. extraEnv entries
// override the inherited environment.
func git(ctx context.Context, dir string, extraEnv []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	// LC_ALL=C keeps --shortstat output parseable regardless of user locale.
	cmd.Env = append(append(os.Environ(), "LC_ALL=C"), extraEnv...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout, cmd.Stderr = &stdout, &stderr
	if err := cmd.Run(); err != nil {
		return "", fmt.Errorf("git %s: %w: %s", strings.Join(args, " "), err, strings.TrimSpace(stderr.String()))
	}
	return strings.TrimSpace(stdout.String()), nil
}

// repoLocks serialises worktree add/remove/prune per repository real path.
var repoLocks sync.Map // string -> *sync.Mutex

func lockRepo(repo string) (unlock func(), err error) {
	abs, err := filepath.Abs(repo)
	if err != nil {
		return nil, err
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return nil, err
	}
	m, _ := repoLocks.LoadOrStore(real, new(sync.Mutex))
	mu := m.(*sync.Mutex)
	mu.Lock()
	return mu.Unlock, nil
}

// DefaultBranchCommit returns the commit the local default branch points at.
func DefaultBranchCommit(ctx context.Context, repo, defaultBranch string) (string, error) {
	return git(ctx, repo, nil, "rev-parse", "--verify", "refs/heads/"+defaultBranch+"^{commit}")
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

// BranchName returns ar/<number>-<slug>, or ar/<number> when slug is empty.
func BranchName(number int, slug string) string {
	if slug == "" {
		return "ar/" + strconv.Itoa(number)
	}
	return "ar/" + strconv.Itoa(number) + "-" + slug
}

// Path returns the worktree path for a task number under root.
func Path(root string, number int) string {
	return filepath.Join(root, strconv.Itoa(number))
}

// Create adds a worktree at path on a new branch starting at baseCommit.
func Create(ctx context.Context, repo, path, branch, baseCommit string) error {
	unlock, err := lockRepo(repo)
	if err != nil {
		return err
	}
	defer unlock()
	_, err = git(ctx, repo, nil, "worktree", "add", "-b", branch, path, baseCommit)
	return err
}

// Stats are the card fields computed when a round ends.
type Stats struct {
	Commits      int // local commits on the branch since base
	FilesChanged int // committed, uncommitted and untracked changes against base
	Insertions   int
	Deletions    int
	Dirty        bool // uncommitted changes or untracked files present
	MergeCommand string
}

// MergeCommand is run in the workspace directory on the default branch.
func MergeCommand(branch string) string {
	return "git merge " + branch
}

// RoundStats compares the worktree at path, including uncommitted changes
// and untracked files, with baseCommit. The worktree's real index is not
// modified: untracked files are staged into a temporary copy of it.
func RoundStats(ctx context.Context, path, branch, baseCommit string) (Stats, error) {
	st := Stats{MergeCommand: MergeCommand(branch)}

	n, err := git(ctx, path, nil, "rev-list", "--count", baseCommit+".."+branch)
	if err != nil {
		return st, err
	}
	if st.Commits, err = strconv.Atoi(n); err != nil {
		return st, fmt.Errorf("rev-list --count: %w", err)
	}

	short, err := diffWithUntracked(ctx, path, baseCommit)
	if err != nil {
		return st, err
	}
	st.FilesChanged, st.Insertions, st.Deletions = parseShortstat(short)

	if st.Dirty, err = dirty(ctx, path); err != nil {
		return st, err
	}
	return st, nil
}

func diffWithUntracked(ctx context.Context, path, baseCommit string) (string, error) {
	tmp, err := os.MkdirTemp("", "agentrelay-index-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(tmp)
	tmpIndex := filepath.Join(tmp, "index")
	env := []string{"GIT_INDEX_FILE=" + tmpIndex}

	realIndex, err := git(ctx, path, nil, "rev-parse", "--path-format=absolute", "--git-path", "index")
	if err != nil {
		return "", err
	}
	// Copying keeps staged-but-ignored paths and the stat cache, so add -A
	// does not rehash every file.
	if data, err := os.ReadFile(realIndex); err == nil {
		if err := os.WriteFile(tmpIndex, data, 0o600); err != nil {
			return "", err
		}
	} else if os.IsNotExist(err) {
		if _, err := git(ctx, path, env, "read-tree", "HEAD"); err != nil {
			return "", err
		}
	} else {
		return "", err
	}
	if _, err := git(ctx, path, env, "add", "-A"); err != nil {
		return "", err
	}
	return git(ctx, path, env, "diff", "--cached", "--shortstat", baseCommit)
}

var shortstatField = regexp.MustCompile(`(\d+) (file|insertion|deletion)`)

// parseShortstat reads " 3 files changed, 10 insertions(+), 2 deletions(-)".
func parseShortstat(s string) (files, ins, del int) {
	for _, m := range shortstatField.FindAllStringSubmatch(s, -1) {
		v, _ := strconv.Atoi(m[1])
		switch m[2] {
		case "file":
			files = v
		case "insertion":
			ins = v
		case "deletion":
			del = v
		}
	}
	return
}

// dirty reports uncommitted changes or untracked files. --no-optional-locks
// keeps status from rewriting the index while an agent may be using it.
func dirty(ctx context.Context, path string) (bool, error) {
	out, err := git(ctx, path, nil, "--no-optional-locks", "status", "--porcelain", "--untracked-files=normal")
	if err != nil {
		return false, err
	}
	return out != "", nil
}
