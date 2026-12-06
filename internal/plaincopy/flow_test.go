package plaincopy

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"
	"time"
)

// agent runs a shell script in the task copy, standing in for the agent's
// commands in one round.
func agent(t *testing.T, files, script string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-ec", script)
	cmd.Dir = files
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("agent round: %v\n%s", err, out)
	}
}

// TestPlainTaskWithoutPutBackLeavesWorkspaceUnchanged is the data model
// guard for plain copies: a task edits, deletes and creates files (and
// runs git init), takes a follow-up round on the same copy, and is
// stopped, without a put-back. The workspace's tree, content and times are
// as they were, and no .git appears in it.
func TestPlainTaskWithoutPutBackLeavesWorkspaceUnchanged(t *testing.T) {
	gitEnv(t)
	ws := newWorkspace(t)
	before := snapshot(t, ws, true)
	copies := filepath.Join(tempDir(t), "copies")
	dir := Path(copies, 3)
	files := FilesDir(dir)

	// First round: the copy is made before the agent starts.
	if res := mustCreate(t, ws, dir, Options{}); !res.Cloned {
		t.Errorf("Create = %+v, want a clone", res)
	}
	agent(t, files, `
		printf 'edited\n' > a.txt
		rm b.txt
		rm -r old
		mkdir -p new && printf 'new\n' > new/n.txt
		ln -s ../a.txt new/link
		git init -q .
	`)
	var paths []string
	for _, e := range mustDiff(t, dir) {
		if !PutBackable(e) {
			continue
		}
		paths = append(paths, e.Path)
	}
	if want := []string{"a.txt", "b.txt", "new/n.txt", "old/e.txt"}; !slices.Equal(paths, want) {
		t.Errorf("put-back candidates after round 1 = %v, want %v", paths, want)
	}

	// Follow-up round: the existing copy is used as it is.
	res, err := Restore(ws, dir, Options{})
	if err != nil {
		t.Fatal(err)
	}
	if res.Rebuilt {
		t.Error("Restore rebuilt an existing copy")
	}
	agent(t, files, `
		printf 'more\n' >> docs/c.md
		rm docs/deep/d.md
		printf 'x\n' > x.txt
	`)

	// Stop ends the agent's processes and leaves the copy alone. A week
	// later the daily cleanup keeps it, because its changes were not put back.
	now := time.Now()
	cr, err := Cleanup([]Candidate{{Dir: dir, LastActivityAt: now.Add(-8 * day)}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(cr.Removed) != 0 || len(cr.Kept) != 1 || cr.Kept[0].Reason != KeepChanges {
		t.Errorf("Cleanup = %+v, want the copy kept for its changes", cr)
	}

	sameTree(t, "workspace", snapshot(t, ws, true), before)
	noDotGit(t, ws)
	if !exists(files + "/.git/HEAD") {
		t.Error("the agent's git init is missing from the copy")
	}
	if dirty, err := Dirty(dir); err != nil || !dirty {
		t.Errorf("Dirty = %v, %v; want the changes kept in the copy", dirty, err)
	}
	if _, err := os.Lstat(ws + "/x.txt"); err == nil {
		t.Error("a file the agent made reached the workspace")
	}
}
