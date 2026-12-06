package worktree

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
)

// Identity used for automatic commits when the user's global git config
// has no user.name and user.email.
const (
	FallbackName  = "AgentRelay"
	FallbackEmail = "agentrelay@localhost"
)

// CommitMessage is the message of the automatic commit for round k.
func CommitMessage(number, round int) string {
	return fmt.Sprintf("agentrelay: #%d 第 %d 轮", number, round)
}

// AutoCommit commits the worktree's uncommitted changes and untracked files
// to the task branch when round k ends normally (done), and returns the new
// commit, or "" when there was nothing to commit. With the temporary index
// it runs write-tree, commit-tree -p <branch tip> and
// update-ref --no-deref refs/heads/<branch> <new> <tip>; the temporary
// index then replaces the worktree's own index under index.lock, so the
// worktree is clean afterwards. The new objects are in the task's object
// directory: run MergeObjects afterwards.
//
// A non-empty commit with an error means the branch moved but the
// worktree's index could not be replaced.
func (c Copy) AutoCommit(ctx context.Context, round int) (string, error) {
	tip, idx, done, err := c.begin(ctx)
	if err != nil {
		return "", err
	}
	defer done()
	if dirty, err := c.dirty(ctx, idx, tip); err != nil || !dirty {
		return "", err
	}

	// Like git commit: take the worktree's index lock first, so a failure
	// before the ref moves leaves everything as it was.
	target := filepath.Join(c.adminDir(), "index")
	lock, err := os.OpenFile(target+".lock", os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return "", fmt.Errorf("worktree: lock the worktree index: %w", err)
	}
	locked := true
	defer func() {
		if locked {
			lock.Close()
			os.Remove(lock.Name())
		}
	}()

	tree, err := c.git(ctx, idx, "write-tree")
	if err != nil {
		return "", err
	}
	name, email := c.identity(ctx)
	msg := CommitMessage(c.Number, round)
	commit, err := c.gitEnv(ctx, gitTimeout, noIndex, []string{
		"GIT_AUTHOR_NAME=" + name, "GIT_AUTHOR_EMAIL=" + email,
		"GIT_COMMITTER_NAME=" + name, "GIT_COMMITTER_EMAIL=" + email,
	}, "commit-tree", tree, "-p", tip, "-m", msg)
	if err != nil {
		return "", err
	}
	data, err := os.ReadFile(idx)
	if err == nil {
		_, err = lock.Write(data)
	}
	if cerr := lock.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return "", err
	}
	if _, err := c.git(ctx, noIndex, "update-ref", "--no-deref", "-m", msg, "refs/heads/"+c.Branch, commit, tip); err != nil {
		return "", err
	}
	locked = false
	if err := os.Rename(lock.Name(), target); err != nil {
		os.Remove(lock.Name())
		return commit, fmt.Errorf("worktree: branch %s moved to %s, worktree index not replaced: %w", c.Branch, commit, err)
	}
	return commit, nil
}

// identity returns user.name and user.email from the user's global git
// config (~/.gitconfig and the XDG file, following includes), or the
// AgentRelay identity when either is missing.
func (c Copy) identity(ctx context.Context) (name, email string) {
	get := func(key string) string {
		v, _ := c.objectGit(ctx, gitTimeout, "config", "--global", "--includes", "--get", key) // exit 1: not set
		return v
	}
	name, email = get("user.name"), get("user.email")
	if name == "" || email == "" {
		return FallbackName, FallbackEmail
	}
	return name, email
}
