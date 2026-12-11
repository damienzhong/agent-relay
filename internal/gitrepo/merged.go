package gitrepo

import (
	"context"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"strings"
)

// Merged reports whether the local branch is already contained in the
// local branch into (git merge-base --is-ancestor). A branch that does not
// exist, or a name git would not take as a branch, is an error.
func (r Repo) Merged(ctx context.Context, branch, into string) (bool, error) {
	if err := r.Check(); err != nil {
		return false, err
	}
	for _, b := range []string{branch, into} {
		if b == "" || strings.HasPrefix(b, "-") || strings.Contains(b, "..") {
			return false, fmt.Errorf("gitrepo: unusable branch name %q", b)
		}
		if _, err := r.Output(ctx, "rev-parse", "--verify", "--quiet", "refs/heads/"+b); err != nil {
			return false, fmt.Errorf("gitrepo: branch %q: %w", b, err)
		}
	}
	err := r.Command(ctx, false, []string{NoIndex}, "merge-base", "--is-ancestor", "refs/heads/"+branch, "refs/heads/"+into).Run()
	var ee *exec.ExitError
	switch {
	case err == nil:
		return true, nil
	case errors.As(err, &ee) && ee.ExitCode() == 1:
		return false, nil
	default:
		return false, fmt.Errorf("gitrepo: merge-base: %w", err)
	}
}

// WorktreeBranch returns the branch checked out in the linked worktree at
// path (absolute, or relative to dir); "" when it is detached. An error
// when no worktree of the repository is there.
func (r Repo) WorktreeBranch(ctx context.Context, path, dir string) (string, error) {
	if !filepath.IsAbs(path) {
		path = filepath.Join(dir, path)
	}
	want := realOrClean(path)
	out, err := r.Output(ctx, "worktree", "list", "--porcelain")
	if err != nil {
		return "", err
	}
	var cur string
	found := false
	for _, line := range strings.Split(out, "\n") {
		switch {
		case strings.HasPrefix(line, "worktree "):
			if found {
				return "", nil // the matching entry had no branch line: detached
			}
			cur = realOrClean(strings.TrimPrefix(line, "worktree "))
			found = cur == want
		case found && strings.HasPrefix(line, "branch refs/heads/"):
			return strings.TrimPrefix(line, "branch refs/heads/"), nil
		}
	}
	if found {
		return "", nil
	}
	return "", fmt.Errorf("gitrepo: no worktree at %s", path)
}

func realOrClean(p string) string {
	if real, err := filepath.EvalSymlinks(p); err == nil {
		return real
	}
	return filepath.Clean(p)
}
