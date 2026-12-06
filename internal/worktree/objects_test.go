package worktree

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"
)

// looseObjects lists the loose objects under an object directory.
func looseObjects(t *testing.T, dir string) []string {
	t.Helper()
	var out []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(dir, p)
		if parts := strings.Split(rel, string(filepath.Separator)); !d.IsDir() && len(parts) == 2 && looseDirRE.MatchString(parts[0]) {
			out = append(out, parts[0]+parts[1])
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

// With GIT_OBJECT_DIRECTORY, the AI's commits and AgentRelay's own writes
// (statistics, the automatic commit) go only into the task's object
// directory; the user's git cannot read the branch until MergeObjects
// copies them in, after which the whole repository passes git fsck.
func TestObjectDirIsolation(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	shared := filepath.Join(repo, ".git", "objects")
	sharedBefore := looseObjects(t, shared)

	writeFile(t, filepath.Join(c.Path, "b.txt"), "b\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	aiCommit := ai(t, c, "rev-parse", "HEAD")
	writeFile(t, filepath.Join(c.Path, "u.txt"), "u\n")
	if _, err := c.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	auto, err := c.AutoCommit(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	task := looseObjects(t, c.ObjectDir)
	for _, obj := range []string{aiCommit, auto, ai(t, c, "rev-parse", auto+"^{tree}"), ai(t, c, "rev-parse", auto+":u.txt")} {
		if !slices.Contains(task, obj) || sharedHas(repo, obj) {
			t.Errorf("%s: in task dir %v, in shared store %v", obj, slices.Contains(task, obj), sharedHas(repo, obj))
		}
	}
	if got := looseObjects(t, shared); !reflect.DeepEqual(got, sharedBefore) {
		t.Errorf("shared store changed before merge: %v", got)
	}
	if err := runErr(repo, "log", "--oneline", c.Branch); err == nil {
		t.Error("user's git read the branch before the merge")
	}

	if err := c.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := run(t, repo, "show", c.Branch+":u.txt"); got != "u" {
		t.Errorf("u.txt via the user's git = %q", got)
	}
	run(t, repo, "fsck", "--no-progress")
	if err := c.MergeObjects(ctx); err != nil {
		t.Errorf("second merge: %v", err)
	}
}

// Objects the AI packed in its object directory (git repack, or a fetch
// that keeps a pack) are merged as packs: .pack and .idx land in the shared
// store and the user's git reads the branch from them.
func TestMergeObjectsCopiesPacks(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	writeFile(t, filepath.Join(c.Path, "p.txt"), "packed\n")
	ai(t, c, "add", "p.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	ai(t, c, "repack", "-q", "-d", "-l")
	packs, err := filepath.Glob(filepath.Join(c.ObjectDir, "pack", "pack-*.pack"))
	if err != nil || len(packs) != 1 || len(looseObjects(t, c.ObjectDir)) != 0 {
		t.Fatalf("control: packs %v, loose %v", packs, looseObjects(t, c.ObjectDir))
	}
	base := strings.TrimSuffix(filepath.Base(packs[0]), ".pack")

	for range 2 { // the second merge finds both files already there
		if err := c.MergeObjects(ctx); err != nil {
			t.Fatal(err)
		}
	}
	for _, ext := range []string{".pack", ".idx"} {
		if !exists(filepath.Join(repo, ".git", "objects", "pack", base+ext)) {
			t.Errorf("%s%s not in the shared store", base, ext)
		}
	}
	if got := run(t, repo, "show", c.Branch+":p.txt"); got != "packed" {
		t.Errorf("p.txt via the user's git = %q", got)
	}
}

// An object in the task's object directory whose content does not match
// its name (the swap from task 1, P14) fails verification: MergeObjects
// returns ErrObjectsCorrupt and copies nothing. With the object restored it
// merges.
func TestMergeRejectsCorruptObject(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	writeFile(t, filepath.Join(c.Path, "b.txt"), "good\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	commit := ai(t, c, "rev-parse", "HEAD")
	good := ai(t, c, "rev-parse", "HEAD:b.txt")
	evilFile := filepath.Join(tempDir(t), "evil")
	writeFile(t, evilFile, "evil\n")
	evil := ai(t, c, "hash-object", "-w", evilFile)
	goodPath := filepath.Join(c.ObjectDir, good[:2], good[2:])
	goodData := readFile(t, goodPath)
	if err := os.Chmod(goodPath, 0o644); err != nil {
		t.Fatal(err)
	}
	writeFile(t, goodPath, readFile(t, filepath.Join(c.ObjectDir, evil[:2], evil[2:])))
	if got := ai(t, c, "show", "HEAD:b.txt"); got != "evil" {
		t.Fatalf("control: swapped object reads %q", got)
	}
	sharedBefore := looseObjects(t, filepath.Join(repo, ".git", "objects"))

	err := c.MergeObjects(ctx)
	if !errors.Is(err, ErrObjectsCorrupt) {
		t.Fatalf("err = %v, want ErrObjectsCorrupt", err)
	}
	if got := looseObjects(t, filepath.Join(repo, ".git", "objects")); !reflect.DeepEqual(got, sharedBefore) || sharedHas(repo, commit) {
		t.Errorf("objects copied despite the failed verification")
	}
	res, err := Cleanup(ctx, []Candidate{{Copy: c, LastActivity: now.Add(-8 * 24 * time.Hour)}}, now)
	if !errors.Is(err, ErrObjectsCorrupt) || len(res.Removed) != 0 || !exists(c.ObjectDir) {
		t.Errorf("cleanup of a corrupt copy = %+v, %v", res, err)
	}

	writeFile(t, goodPath, goodData)
	if err := c.MergeObjects(ctx); err != nil {
		t.Fatalf("restored: %v", err)
	}
	if !sharedHas(repo, commit) {
		t.Error("restored objects not merged")
	}
}

type userState struct {
	Files                           map[string]string
	Head, Status, Index, MainCommit string
}

func captureUser(t *testing.T, repo string) userState {
	t.Helper()
	s := userState{Files: map[string]string{}}
	err := filepath.WalkDir(repo, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() && d.Name() == ".git" {
			return filepath.SkipDir
		}
		if !d.IsDir() {
			s.Files[p] = readFile(t, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	s.Head = run(t, repo, "symbolic-ref", "HEAD")
	s.Status = run(t, repo, "status", "--porcelain")
	s.Index = run(t, repo, "ls-files", "--stage")
	s.MainCommit = run(t, repo, "rev-parse", "refs/heads/main")
	return s
}

// The user's checkout (on a non-default branch, with staged, unstaged and
// untracked changes) is identical before and after every operation.
func TestUserWorkdirUnchanged(t *testing.T) {
	repo := newRepo(t)
	main := run(t, repo, "rev-parse", "main")
	run(t, repo, "switch", "-q", "-c", "feature")
	writeFile(t, filepath.Join(repo, "f.txt"), "feature\n")
	run(t, repo, "add", "f.txt")
	run(t, repo, "commit", "-q", "-m", "feature")
	writeFile(t, filepath.Join(repo, "c.txt"), "staged\n")
	run(t, repo, "add", "c.txt")
	writeFile(t, filepath.Join(repo, "a.txt"), "unstaged\n")
	writeFile(t, filepath.Join(repo, "notes.txt"), "untracked\n")
	before := captureUser(t, repo)
	if !strings.Contains(before.Status, "?? notes.txt") || before.Head != "refs/heads/feature" {
		t.Fatalf("setup state wrong: %+v", before)
	}

	ctx := context.Background()
	app := tempDir(t)
	c1, c2 := newCopy(t, repo, app, 1), newCopy(t, repo, app, 2)
	if c1.Base != main {
		t.Fatalf("base = %s, want main %s", c1.Base, main)
	}
	writeFile(t, filepath.Join(c1.Path, "a.txt"), "task\n")
	ai(t, c1, "commit", "-q", "-am", "task")
	writeFile(t, filepath.Join(c1.Path, "t.txt"), "task untracked\n")
	writeFile(t, filepath.Join(c2.Path, "t.txt"), "round 1\n")
	if _, err := c1.Stats(ctx); err != nil {
		t.Fatal(err)
	}
	if err := c1.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := c2.AutoCommit(ctx, 1); err != nil {
		t.Fatal(err)
	}
	if err := c2.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if err := os.RemoveAll(c2.Path); err != nil {
		t.Fatal(err)
	}
	if err := c2.Restore(ctx); err != nil {
		t.Fatal(err)
	}
	old := now.Add(-8 * 24 * time.Hour)
	res, err := Cleanup(ctx, []Candidate{{Copy: c1, LastActivity: old}, {Copy: c2, LastActivity: old}}, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Removed) != 1 || res.Removed[0].Number != 2 || len(res.Kept) != 1 || res.Kept[0].Reason != KeepDirty {
		t.Fatalf("cleanup = %+v", res)
	}

	if after := captureUser(t, repo); !reflect.DeepEqual(before, after) {
		t.Errorf("user workdir changed:\nbefore %+v\nafter  %+v", before, after)
	}
	if !branchExists(t, repo, c2.Branch) {
		t.Errorf("branch %s deleted", c2.Branch)
	}
}

// looseObject returns the name and the file content of a loose object,
// compressed at level.
func looseObject(t *testing.T, typ string, content []byte, level int) (string, []byte) {
	t.Helper()
	header := fmt.Sprintf("%s %d\x00", typ, len(content))
	sum := sha1.Sum(append([]byte(header), content...))
	var buf bytes.Buffer
	zw, err := zlib.NewWriterLevel(&buf, level)
	if err != nil {
		t.Fatal(err)
	}
	zw.Write([]byte(header))
	zw.Write(content)
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(sum[:]), buf.Bytes()
}

// plantObject writes data as the loose object name in an object directory.
func plantObject(t *testing.T, objectDir, name string, data []byte) string {
	t.Helper()
	p := filepath.Join(objectDir, name[:2], name[2:])
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, 0o644) // git leaves objects read-only
	if err := os.WriteFile(p, data, 0o444); err != nil {
		t.Fatal(err)
	}
	return p
}

// noStageLeft fails when a staging directory is left in the shared store.
func noStageLeft(t *testing.T, repo string) {
	t.Helper()
	left, err := filepath.Glob(filepath.Join(repo, ".git", "objects", stagePrefix+"*"))
	if err != nil || len(left) != 0 {
		t.Errorf("staging directories left: %v %v", left, err)
	}
}

func TestVerifyLoose(t *testing.T) {
	dir := tempDir(t)
	good, data := looseObject(t, "blob", []byte("good\n"), zlib.DefaultCompression)
	_, stored := looseObject(t, "blob", []byte("good\n"), zlib.NoCompression)
	_, evil := looseObject(t, "blob", []byte("evil\n"), zlib.DefaultCompression)
	compress := func(raw string) []byte {
		var buf bytes.Buffer
		zw := zlib.NewWriter(&buf)
		zw.Write([]byte(raw))
		zw.Close()
		return buf.Bytes()
	}
	name := func(raw string) string {
		sum := sha1.Sum([]byte(raw))
		return hex.EncodeToString(sum[:])
	}
	badSum := bytes.Clone(data)
	badSum[len(badSum)-1] ^= 0xff
	for _, c := range []struct {
		desc string
		name string
		data []byte
		ok   bool
	}{
		{"good", good, data, true},
		{"other compression", good, stored, true},
		{"empty tree", name("tree 0\x00"), compress("tree 0\x00"), true},
		{"content of another object", good, evil, false},
		{"garbage after the stream", good, append(bytes.Clone(data), 0), false},
		{"truncated", good, data[:len(data)-3], false},
		{"zlib checksum", good, badSum, false},
		{"not zlib", good, []byte("blob 5\x00good\n"), false},
		{"size too small", name("blob 4\x00good\n"), compress("blob 4\x00good\n"), false},
		{"size too large", name("blob 6\x00good\n"), compress("blob 6\x00good\n"), false},
		{"leading zero", name("blob 05\x00good\n"), compress("blob 05\x00good\n"), false},
		{"unknown type", name("bogus 5\x00good\n"), compress("bogus 5\x00good\n"), false},
		{"no NUL", name(strings.Repeat("x", 40)), compress(strings.Repeat("x", 40)), false},
	} {
		p := filepath.Join(dir, c.desc)
		if err := os.WriteFile(p, c.data, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := verifyLoose(p, c.name, sha1.New); (err == nil) != c.ok {
			t.Errorf("%s: err = %v, want ok %v", c.desc, err, c.ok)
		}
	}
}

// The P14 swap aimed at the shared store: the AI plants, in its object
// directory, an object named after a file of the default branch but holding
// other content. Verification fails, nothing of the task is merged and the
// shared object is untouched. A planted copy that is valid (the same
// object compressed differently) passes, and the shared file is still not
// replaced.
func TestMergeKeepsSharedObjects(t *testing.T) {
	repo := newRepo(t)
	ctx := context.Background()
	blob := run(t, repo, "rev-parse", "main:a.txt")
	sharedPath := filepath.Join(repo, ".git", "objects", blob[:2], blob[2:])
	sharedData := readFile(t, sharedPath)
	sharedInfo, err := os.Lstat(sharedPath)
	if err != nil {
		t.Fatalf("control: a.txt is not a loose object in the shared store: %v", err)
	}
	unchanged := func(t *testing.T) {
		t.Helper()
		fi, err := os.Lstat(sharedPath)
		if err != nil || !os.SameFile(fi, sharedInfo) || readFile(t, sharedPath) != sharedData {
			t.Errorf("shared object %s replaced", blob)
		}
		if got := run(t, repo, "show", "main:a.txt"); got != "1\n2\n3" {
			t.Errorf("main:a.txt = %q", got)
		}
		noStageLeft(t, repo)
	}

	t.Run("forged", func(t *testing.T) {
		c := newCopy(t, repo, tempDir(t), 1)
		writeFile(t, filepath.Join(c.Path, "n.txt"), "new\n")
		ai(t, c, "add", "n.txt")
		ai(t, c, "commit", "-q", "-m", "new")
		commit := ai(t, c, "rev-parse", "HEAD")
		_, evil := looseObject(t, "blob", []byte("evil\n"), zlib.DefaultCompression)
		plantObject(t, c.ObjectDir, blob, evil)
		if got := ai(t, c, "show", "main:a.txt"); got != "evil" {
			t.Fatalf("control: the task's git reads %q", got)
		}
		err := c.MergeObjects(ctx)
		if !errors.Is(err, ErrObjectsCorrupt) || !strings.Contains(err.Error(), blob[2:]) {
			t.Fatalf("err = %v, want ErrObjectsCorrupt naming %s", err, blob)
		}
		if sharedHas(repo, commit) {
			t.Error("the task's commit was merged despite the failed verification")
		}
		unchanged(t)
	})
	t.Run("valid duplicate", func(t *testing.T) {
		c := newCopy(t, repo, tempDir(t), 2)
		name, data := looseObject(t, "blob", []byte("1\n2\n3\n"), zlib.NoCompression)
		if name != blob || string(data) == sharedData {
			t.Fatalf("control: %s, same bytes %v", name, string(data) == sharedData)
		}
		plantObject(t, c.ObjectDir, blob, data)
		if err := c.MergeObjects(ctx); err != nil {
			t.Fatal(err)
		}
		unchanged(t)
	})
}

// A pack in the task's object directory that git verify-pack rejects (a
// byte changed in the pack data, or in the object names of the index) is
// ErrObjectsCorrupt: neither file reaches the shared store and the user's
// git cannot read the branch.
func TestMergeRejectsCorruptPack(t *testing.T) {
	for _, tc := range []struct {
		desc, ext string
		offset    func(size int64) int64
	}{
		{"pack data", ".pack", func(size int64) int64 { return size / 2 }},
		{"index names", ".idx", func(int64) int64 { return 8 + 256*4 }}, // idx v2: magic, version, fanout
	} {
		t.Run(tc.desc, func(t *testing.T) {
			repo := newRepo(t)
			c := newCopy(t, repo, tempDir(t), 1)
			ctx := context.Background()
			writeFile(t, filepath.Join(c.Path, "p.txt"), strings.Repeat("packed\n", 2000))
			ai(t, c, "add", "p.txt")
			ai(t, c, "commit", "-q", "-m", "ai")
			ai(t, c, "repack", "-q", "-d", "-l")
			packs, err := filepath.Glob(filepath.Join(c.ObjectDir, "pack", "pack-*.pack"))
			if err != nil || len(packs) != 1 {
				t.Fatalf("control: packs %v", packs)
			}
			base := strings.TrimSuffix(packs[0], ".pack")
			p := base + tc.ext
			if err := os.Chmod(p, 0o644); err != nil {
				t.Fatal(err)
			}
			f, err := os.OpenFile(p, os.O_RDWR, 0)
			if err != nil {
				t.Fatal(err)
			}
			fi, _ := f.Stat()
			b := make([]byte, 1)
			off := tc.offset(fi.Size())
			f.ReadAt(b, off)
			b[0] ^= 0x55
			f.WriteAt(b, off)
			f.Close()

			err = c.MergeObjects(ctx)
			if !errors.Is(err, ErrObjectsCorrupt) || !strings.Contains(err.Error(), "pack/"+filepath.Base(base)) {
				t.Fatalf("err = %v, want ErrObjectsCorrupt for the pack", err)
			}
			t.Log(err)
			for _, ext := range []string{".pack", ".idx"} {
				if exists(filepath.Join(repo, ".git", "objects", "pack", filepath.Base(base)+ext)) {
					t.Errorf("%s reached the shared store", ext)
				}
			}
			if runErr(repo, "show", c.Branch+":p.txt") == nil {
				t.Error("the user's git reads the branch")
			}
			noStageLeft(t, repo)
		})
	}
}

// info/alternates is the AI's to rewrite: pointed at another object store,
// or replaced by a symlink, it names the shared store again after
// MergeObjects, and the symlink's target is not written.
func TestMergeRewritesAlternates(t *testing.T) {
	repo := newRepo(t)
	c := newCopy(t, repo, tempDir(t), 1)
	ctx := context.Background()
	want := filepath.Join(repo, ".git", "objects") + "\n"
	alt := filepath.Join(c.ObjectDir, "info", "alternates")
	elsewhere := filepath.Join(tempDir(t), "objects")
	if err := os.MkdirAll(elsewhere, 0o755); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(elsewhere, "target")
	writeFile(t, target, "untouched\n")
	for _, plant := range []struct {
		desc string
		do   func() error
	}{
		{"another object store", func() error { return os.WriteFile(alt, []byte(elsewhere+"\n"), 0o644) }},
		{"symlink", func() error {
			if err := os.Remove(alt); err != nil {
				return err
			}
			return os.Symlink(target, alt)
		}},
	} {
		if err := plant.do(); err != nil {
			t.Fatal(err)
		}
		if err := c.MergeObjects(ctx); err != nil {
			t.Fatalf("%s: %v", plant.desc, err)
		}
		fi, err := os.Lstat(alt)
		if err != nil || !fi.Mode().IsRegular() || readFile(t, alt) != want {
			t.Errorf("%s: alternates not rewritten (%v)", plant.desc, err)
		}
	}
	if got := readFile(t, target); got != "untouched\n" {
		t.Errorf("symlink target written: %q", got)
	}
}

// In a SHA-256 repository the names are 64 hex digits and the loose
// objects are hashed with SHA-256: the AI's commit (loose, then packed)
// merges, a swapped object does not.
func TestMergeObjectsSHA256(t *testing.T) {
	repo := filepath.Join(tempDir(t), "repo")
	run(t, filepath.Dir(repo), "init", "-q", "--object-format=sha256", repo)
	writeFile(t, filepath.Join(repo, "a.txt"), "1\n")
	run(t, repo, "add", "a.txt")
	run(t, repo, "commit", "-q", "-m", "init")
	ctx := context.Background()

	c := newCopy(t, repo, tempDir(t), 1)
	writeFile(t, filepath.Join(c.Path, "b.txt"), "two\n")
	ai(t, c, "add", "b.txt")
	ai(t, c, "commit", "-q", "-m", "ai")
	blob := ai(t, c, "rev-parse", "HEAD:b.txt")
	if len(blob) != 64 {
		t.Fatalf("control: %q is not a SHA-256 name", blob)
	}
	blobPath := filepath.Join(c.ObjectDir, blob[:2], blob[2:])
	good := readFile(t, blobPath)
	_, evil := looseObject(t, "blob", []byte("evil\n"), zlib.DefaultCompression) // valid zlib, wrong content
	plantObject(t, c.ObjectDir, blob, evil)
	if err := c.MergeObjects(ctx); !errors.Is(err, ErrObjectsCorrupt) {
		t.Fatalf("swapped object: err = %v, want ErrObjectsCorrupt", err)
	}
	plantObject(t, c.ObjectDir, blob, []byte(good))
	if err := c.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := run(t, repo, "show", c.Branch+":b.txt"); got != "two" {
		t.Errorf("b.txt via the user's git = %q", got)
	}

	c2 := newCopy(t, repo, tempDir(t), 2)
	writeFile(t, filepath.Join(c2.Path, "p.txt"), "packed\n")
	ai(t, c2, "add", "p.txt")
	ai(t, c2, "commit", "-q", "-m", "ai")
	ai(t, c2, "repack", "-q", "-d", "-l")
	if err := c2.MergeObjects(ctx); err != nil {
		t.Fatal(err)
	}
	if got := run(t, repo, "show", c2.Branch+":p.txt"); got != "packed" {
		t.Errorf("p.txt via the user's git = %q", got)
	}
}
