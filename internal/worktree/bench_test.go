package worktree

import (
	"bufio"
	"context"
	"fmt"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// BenchmarkMergeObjectsLargeRepo measures MergeObjects on a repository whose
// shared object store holds one synthetic pack of about 800 MB: 800 random
// 1 MiB blobs in the history of main, not in its tip. Three cases, recorded
// in verification/task-4-v4.md:
//
//   - fsck-reference: the git fsck the previous MergeObjects ran, for a task
//     with one small commit (it verifies every pack, the shared one too);
//   - merge-small-task: MergeObjects for that task;
//   - merge-800MB-task-pack: MergeObjects for a task whose own object
//     directory holds another 800 MB pack (the worst case: copy and
//     verify-pack all of it).
//
// It is not part of the regular tests:
//
//	go test -run '^$' -bench MergeObjectsLargeRepo -benchtime 1x ./internal/worktree/
func BenchmarkMergeObjectsLargeRepo(b *testing.B) {
	const blobs, size = 800, 1 << 20
	ctx := context.Background()
	root, err := filepath.EvalSymlinks(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	repo := filepath.Join(root, "repo")
	gitB(b, nil, root, "init", "-q", repo)
	fastImport(b, nil, repo, "refs/heads/main", "", blobs, size, 1)
	b.Logf("shared packs: %s", packSizes(b, filepath.Join(repo, ".git", "objects")))

	app := filepath.Join(root, "app")
	task := func(n int) Copy {
		base, err := Repo{Dir: repo}.DefaultBranchCommit(ctx, "main")
		if err != nil {
			b.Fatal(err)
		}
		c := Copy{Repo: Repo{Dir: repo}, Number: n, Path: Path(filepath.Join(app, "worktrees"), n),
			Branch: BranchName(n, ""), Base: base, ObjectDir: filepath.Join(app, "objects", fmt.Sprint(n))}
		if err := c.Create(ctx); err != nil {
			b.Fatal(err)
		}
		return c
	}

	small := task(1)
	if err := os.WriteFile(filepath.Join(small.Path, "w.txt"), []byte("work\n"), 0o644); err != nil {
		b.Fatal(err)
	}
	objEnv := []string{"GIT_OBJECT_DIRECTORY=" + small.ObjectDir}
	gitB(b, objEnv, small.Path, "add", "w.txt")
	gitB(b, objEnv, small.Path, "commit", "-q", "-m", "work")
	tip := gitB(b, objEnv, small.Path, "rev-parse", "HEAD")

	b.Run("fsck-reference", func(b *testing.B) {
		for b.Loop() {
			cmd := small.Repo.Command(ctx, false, append(objEnv, "GIT_INDEX_FILE="+noIndex), "fsck", "--no-dangling", "--no-progress", tip)
			if out, err := cmd.CombinedOutput(); err != nil {
				b.Fatalf("fsck: %v\n%s", err, out)
			}
		}
	})
	b.Run("merge-small-task", func(b *testing.B) {
		for b.Loop() {
			if err := small.MergeObjects(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})

	big := task(2)
	bigEnv := []string{"GIT_DIR=" + filepath.Join(repo, ".git"), "GIT_OBJECT_DIRECTORY=" + big.ObjectDir}
	fastImport(b, bigEnv, repo, "refs/heads/"+big.Branch, big.Base, blobs, size, 2)
	b.Logf("task packs: %s", packSizes(b, big.ObjectDir))
	b.Run("merge-800MB-task-pack", func(b *testing.B) {
		for b.Loop() {
			if err := big.MergeObjects(ctx); err != nil {
				b.Fatal(err)
			}
		}
	})
	if got := gitB(b, nil, repo, "cat-file", "-t", big.Branch+"^:big/0001.bin"); got != "blob" {
		b.Errorf("merged task pack not readable: %q", got)
	}
}

func gitB(b *testing.B, env []string, dir string, args ...string) string {
	b.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), env...)
	out, err := cmd.CombinedOutput()
	if err != nil {
		b.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// fastImport commits blobs random blobs of size bytes under big/ on ref
// (starting from parent, or a root commit), then, from that commit, a
// commit that removes them and adds a.txt, so they are only in history.
func fastImport(b *testing.B, env []string, repo, ref, parent string, blobs, size int, seed uint64) {
	b.Helper()
	cmd := exec.Command("git", "-C", repo, "fast-import", "--quiet")
	cmd.Env = append(os.Environ(), env...)
	in, err := cmd.StdinPipe()
	if err != nil {
		b.Fatal(err)
	}
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		b.Fatal(err)
	}
	w := bufio.NewWriterSize(in, 1<<20)
	rng := rand.NewChaCha8([32]byte{byte(seed)})
	buf := make([]byte, size)
	for i := 1; i <= blobs; i++ {
		rng.Read(buf)
		fmt.Fprintf(w, "blob\nmark :%d\ndata %d\n", i, size)
		w.Write(buf)
		w.WriteString("\n")
	}
	fmt.Fprintf(w, "commit %s\nmark :%d\ncommitter Synthetic <synthetic@example.invalid> 1700000000 +0000\ndata 3\nbig\n", ref, blobs+1)
	if parent != "" {
		fmt.Fprintf(w, "from %s\n", parent)
	}
	for i := 1; i <= blobs; i++ {
		fmt.Fprintf(w, "M 100644 :%d big/%04d.bin\n", i, i)
	}
	fmt.Fprintf(w, "\ncommit %s\ncommitter Synthetic <synthetic@example.invalid> 1700000001 +0000\ndata 5\nsmall\nfrom :%d\nD big\nM 100644 inline a.txt\ndata 2\n1\n\n", ref, blobs+1)
	if err := w.Flush(); err != nil {
		b.Fatal(err)
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		b.Fatalf("fast-import: %v\n%s", err, stderr.String())
	}
}

func packSizes(b *testing.B, objectDir string) string {
	b.Helper()
	packs, err := filepath.Glob(filepath.Join(objectDir, "pack", "*.pack"))
	if err != nil {
		b.Fatal(err)
	}
	var out []string
	for _, p := range packs {
		fi, err := os.Stat(p)
		if err != nil {
			b.Fatal(err)
		}
		out = append(out, fmt.Sprintf("%s %.0f MB", filepath.Base(p), float64(fi.Size())/1e6))
	}
	return strings.Join(out, ", ")
}
