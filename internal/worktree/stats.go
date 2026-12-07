package worktree

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

// Stats are the card fields computed when a round ends.
type Stats struct {
	Commits      int          // local commits on the branch since base
	FilesChanged int          // committed, uncommitted and untracked changes against base
	Insertions   int          //
	Deletions    int          //
	Files        []FileChange // the same changes, one per path
	Dirty        bool         // uncommitted changes or untracked files against the branch
	MergeCommand string
}

// FileChange is one entry of `git diff --name-status --no-renames`.
type FileChange struct {
	Status string // A added, M modified, D deleted, T type changed
	Path   string // relative to the worktree root, slash-separated
}

// diffFlags keep diffs to git's own code: no external diff or textconv
// program configured by attributes, renames shown as delete plus add.
var diffFlags = []string{"--no-ext-diff", "--no-textconv", "--no-renames"}

// Stats compares the worktree, including uncommitted changes and untracked
// files, with Base and with the branch tip. Neither the worktree's index
// nor the repository's is modified: changes are staged into a temporary
// copy of the worktree's index.
func (c Copy) Stats(ctx context.Context) (Stats, error) {
	st := Stats{MergeCommand: MergeCommand(c.Branch)}
	tip, idx, done, err := c.begin(ctx)
	if err != nil {
		return st, err
	}
	defer done()

	n, err := c.git(ctx, noIndex, "rev-list", "--count", c.Base+".."+tip)
	if err != nil {
		return st, err
	}
	if st.Commits, err = strconv.Atoi(n); err != nil {
		return st, fmt.Errorf("rev-list --count: %w", err)
	}
	short, err := c.git(ctx, idx, append(append([]string{"diff", "--cached", "--shortstat"}, diffFlags...), c.Base)...)
	if err != nil {
		return st, err
	}
	st.FilesChanged, st.Insertions, st.Deletions = parseShortstat(short)
	names, err := c.git(ctx, idx, append(append([]string{"diff", "--cached", "--name-status", "-z"}, diffFlags...), c.Base)...)
	if err != nil {
		return st, err
	}
	if st.Files, err = parseNameStatus(names); err != nil {
		return st, err
	}
	st.Dirty, err = c.dirty(ctx, idx, tip)
	return st, err
}

// begin checks the copy and its paths, resolves the branch tip, rewrites
// the alternates file and builds the temporary index. done removes it.
func (c Copy) begin(ctx context.Context) (tip, idx string, done func(), err error) {
	if err := c.check(); err != nil {
		return "", "", nil, err
	}
	if err := c.checkPaths(); err != nil {
		return "", "", nil, err
	}
	if err := c.prepareObjects(); err != nil {
		return "", "", nil, err
	}
	if tip, err = c.tip(ctx); err != nil {
		return "", "", nil, err
	}
	idx, done, err = c.tempIndex(ctx, tip)
	return tip, idx, done, err
}

// tempIndex copies the worktree's own index, .git/worktrees/<n>/index, to a
// private temporary file and runs `git add -A` on it, so it holds the
// worktree as it is, untracked files included. Copying keeps staged paths
// that are ignored and the stat cache. Without an index file the copy
// starts from the branch tip.
func (c Copy) tempIndex(ctx context.Context, tip string) (string, func(), error) {
	dir, err := os.MkdirTemp("", "agentrelay-index-")
	if err != nil {
		return "", nil, err
	}
	done := func() { os.RemoveAll(dir) }
	idx := filepath.Join(dir, "index")
	data, err := readRegular(filepath.Join(c.adminDir(), "index"))
	switch {
	case err == nil:
		err = os.WriteFile(idx, data, 0o600)
	case errors.Is(err, fs.ErrNotExist):
		_, err = c.git(ctx, idx, "read-tree", tip)
	}
	if err == nil {
		_, err = c.git(ctx, idx, "add", "-A")
	}
	if err != nil {
		done()
		return "", nil, err
	}
	return idx, done, nil
}

// dirty reports whether the temporary index differs from the branch tip.
func (c Copy) dirty(ctx context.Context, idx, tip string) (bool, error) {
	_, err := c.git(ctx, idx, append(append([]string{"diff", "--cached", "--quiet"}, diffFlags...), tip)...)
	if err == nil {
		return false, nil
	}
	if exitCode(err) == 1 {
		return true, nil
	}
	return false, err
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

// parseNameStatus reads `--name-status -z` output: status NUL path NUL ...
func parseNameStatus(s string) ([]FileChange, error) {
	fields := strings.Split(strings.TrimSuffix(s, "\x00"), "\x00")
	if s == "" {
		return nil, nil
	}
	if len(fields)%2 != 0 {
		return nil, fmt.Errorf("worktree: odd --name-status output %q", s)
	}
	out := make([]FileChange, 0, len(fields)/2)
	for i := 0; i < len(fields); i += 2 {
		out = append(out, FileChange{Status: fields[i], Path: fields[i+1]})
	}
	return out, nil
}

// Unpushed counts the branch's commits that the remote-tracking branch of
// remote does not have: commits made after AgentRelay pushed the branch for
// the AI. A remote-tracking branch that does not exist counts as zero (no
// push to compare with).
func (c Copy) Unpushed(ctx context.Context, remote string) (int, error) {
	if err := c.check(); err != nil {
		return 0, err
	}
	if remote == "" || strings.Contains(remote, "..") {
		return 0, nil
	}
	tracking := "refs/remotes/" + remote + "/" + c.Branch
	if _, err := c.git(ctx, noIndex, "rev-parse", "--verify", "--quiet", tracking); err != nil {
		return 0, nil
	}
	n, err := c.git(ctx, noIndex, "rev-list", "--count", tracking+"..refs/heads/"+c.Branch)
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(n)
}
