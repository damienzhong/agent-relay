package idesessions

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/task"
)

const appExe = "/Applications/Agent Relay's.app/Contents/MacOS/agentrelay"

func TestHookContentIsDesigns(t *testing.T) {
	var got any
	if err := json.Unmarshal(HookContent(appExe), &got); err != nil {
		t.Fatal(err)
	}
	var want any
	json.Unmarshal([]byte(`{"version": "v1", "hooks": [{"name": "agentrelay-ide-done", "trigger": "Stop",
		"action": {"type": "command", "command": "'/Applications/Agent Relay'\\''s.app/Contents/MacOS/agentrelay' ide-notify"}, "timeout": 10}]}`), &want)
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("hook file %s", HookContent(appExe))
	}
	if !ours(HookContent(appExe)) || ours([]byte(`{"hooks":[{"name":"agentrelay-ide-done","action":{"command":"say hi"}}]}`)) {
		t.Fatal("ours() is wrong")
	}
}

// The guard test of R9.3's 关闭: after the push is turned off the
// workspaces have no AgentRelay hook file, and .git/info/exclude is byte
// for byte what it was before 开启. A file of the owner's with the hook's
// name is neither overwritten nor removed.
func TestHooksWriteThenRemove(t *testing.T) {
	f := newFixture(t, task.Kiro)
	// notes is a git repository with an exclude of its own; draft is not.
	exclude := filepath.Join(f.notes, ".git", "info", "exclude")
	original := "# git ls-files --others --exclude-from=.git/info/exclude\n*.swp\n.DS_Store\n"
	write(t, exclude, original)
	if err := os.Chmod(exclude, 0o640); err != nil {
		t.Fatal(err)
	}
	h := Hooks{DB: f.db, Executable: appExe}

	plans, err := h.Plan(f.ctx)
	if err != nil {
		t.Fatal(err)
	}
	want := []HookPlan{
		{FolderID: 1, WorkspaceID: 1, Workspace: "notes", Folder: f.notes, File: filepath.Join(f.notes, HookFile), Exclude: exclude, State: HookNew},
		{FolderID: 2, WorkspaceID: 2, Workspace: "draft", Folder: f.draft, File: filepath.Join(f.draft, HookFile), State: HookNew},
	}
	if !reflect.DeepEqual(plans, want) {
		t.Fatalf("plan %+v", plans)
	}
	if _, err := h.Write(f.ctx, 1, 2); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.notes, f.draft} {
		if b, err := os.ReadFile(filepath.Join(dir, HookFile)); err != nil || string(b) != string(HookContent(appExe)) {
			t.Fatalf("hook in %s: %q %v", dir, b, err)
		}
	}
	if b, _ := os.ReadFile(exclude); string(b) != original+HookFile+"\n" {
		t.Fatalf("exclude after writing: %q", b)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace_root WHERE ide_hook_written=1`); n != 2 {
		t.Fatalf("%d workspaces marked", n)
	}
	// Writing again (the app moved) changes nothing but the command.
	h2 := Hooks{DB: f.db, Executable: "/Users/someone/Applications/AgentRelay.app/Contents/MacOS/agentrelay"}
	if err := h2.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.draft, HookFile)); !strings.Contains(string(b), "/Users/someone/") {
		t.Fatalf("refreshed hook %s", b)
	}
	if b, _ := os.ReadFile(exclude); string(b) != original+HookFile+"\n" {
		t.Fatalf("exclude after rewriting: %q", b)
	}

	if err := h.Remove(f.ctx); err != nil {
		t.Fatal(err)
	}
	for _, dir := range []string{f.notes, f.draft} {
		if _, err := os.Lstat(filepath.Join(dir, HookFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("hook left in %s: %v", dir, err)
		}
	}
	b, _ := os.ReadFile(exclude)
	fi, _ := os.Stat(exclude)
	if string(b) != original || fi.Mode().Perm() != 0o640 {
		t.Fatalf("exclude after removing: %q %v", b, fi.Mode())
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace_root WHERE ide_hook_written=1`); n != 0 {
		t.Fatalf("%d workspaces still marked", n)
	}

	// The owner's own file with that name stays untouched both ways.
	mine := `{"version":"v1","hooks":[{"name":"mine","trigger":"Stop","action":{"type":"command","command":"say done"}}]}`
	write(t, filepath.Join(f.draft, HookFile), mine)
	plans, _ = h.Plan(f.ctx, 2)
	if plans[0].State != HookConflict {
		t.Fatalf("plan for the owner's file: %+v", plans)
	}
	if out, err := h.Write(f.ctx, 2); err != nil || out[0].State != HookConflict {
		t.Fatalf("write over the owner's file: %+v %v", out, err)
	}
	if err := h.Remove(f.ctx, 2); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(f.draft, HookFile)); string(b) != mine {
		t.Fatalf("the owner's file became %q", b)
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace_root WHERE ide_hook_written=1`); n != 0 {
		t.Fatalf("%d workspaces marked after a conflict", n)
	}
}

// .kiro as a link is never written through.
func TestHooksRefuseLinks(t *testing.T) {
	f := newFixture(t, task.Kiro)
	target := filepath.Join(f.root, "target")
	mkdir(t, target)
	if err := os.Symlink(target, filepath.Join(f.draft, ".kiro")); err != nil {
		t.Fatal(err)
	}
	h := Hooks{DB: f.db, Executable: appExe}
	out, err := h.Write(f.ctx, 2)
	if err != nil || out[0].State != HookConflict {
		t.Fatalf("write %+v %v", out, err)
	}
	if entries, _ := os.ReadDir(target); len(entries) != 0 {
		t.Fatalf("written through the link: %v", entries)
	}
}

// The hook file AgentRelay writes is the one the Kiro executor's workspace
// check skips, so a task in that workspace still starts; the run works in
// the workspace and leaves the file where it is.
func TestHookFileDoesNotStopKiro(t *testing.T) {
	if HookFile != kiro.IDEHookFile {
		t.Fatalf("hook file %s, Kiro skips %s", HookFile, kiro.IDEHookFile)
	}
	f := newFixture(t, task.Kiro)
	if _, err := (Hooks{DB: f.db, Executable: appExe}).Write(f.ctx, 1); err != nil {
		t.Fatal(err)
	}
	f.send("新任务：看一下笔记")
	r := f.lastRound()
	f.waitDone(r)
	reqs := f.kiro.requests()
	if len(reqs) != 1 || reqs[0].Workspace != f.notes {
		t.Fatalf("runs %+v", reqs)
	}
	if _, err := os.Lstat(filepath.Join(f.notes, HookFile)); err != nil {
		t.Fatalf("hook file gone from the workspace: %v", err)
	}
}

// With Global the push is one file in ~/.kiro/hooks for every workspace:
// listed before it is written, written once confirmed, the folder files
// of before taken out (Refresh moves them over too, so the push comes
// once), rewritten when the app moved, removed on 关闭. Another file of
// that name is left alone, and then the folder files stay.
func TestGlobalHook(t *testing.T) {
	f := newFixture(t, task.Kiro)
	global := filepath.Join(t.TempDir(), ".kiro", "hooks", HookName+".json")
	folders := Hooks{DB: f.db, Executable: appExe}
	if _, err := folders.Write(f.ctx, 1, 2); err != nil { // an older version wrote the folder files
		t.Fatal(err)
	}
	h := Hooks{DB: f.db, Executable: appExe, Global: global}
	plans, err := h.Plan(f.ctx)
	if err != nil || len(plans) != 1 || plans[0].File != global || plans[0].State != HookNew || plans[0].Workspace != GlobalWorkspace {
		t.Fatalf("plan %+v %v", plans, err)
	}
	if err := h.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(global)
	if err != nil || string(data) != string(HookContent(appExe)) {
		t.Fatalf("global hook after Refresh: %q %v", data, err)
	}
	for _, dir := range []string{f.notes, f.draft} {
		if _, err := os.Stat(filepath.Join(dir, HookFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("folder file left in %s: %v", dir, err)
		}
	}
	if n := f.count(`SELECT COUNT(*) FROM workspace_root WHERE ide_hook_written=1`); n != 0 {
		t.Fatalf("%d folders still marked", n)
	}
	// The app moved.
	moved := Hooks{DB: f.db, Executable: "/Applications/AgentRelay.app/Contents/MacOS/agentrelay", Global: global}
	if err := moved.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(global); string(data) != string(HookContent(moved.Executable)) {
		t.Fatalf("not rewritten after the move: %s", data)
	}
	if err := moved.Remove(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(global); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("global hook after 关闭: %v", err)
	}
	// Not written yet: Refresh writes nothing.
	if err := h.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(global); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("Refresh wrote an unconfirmed hook: %v", err)
	}
	// Another file with that name: left alone, nothing written.
	write(t, global, `{"version":"v1","hooks":[]}`)
	if plans, _ := h.Plan(f.ctx); plans[0].State != HookConflict {
		t.Fatalf("plan with the owner's file %+v", plans)
	}
	if _, err := h.Write(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(global); string(data) != `{"version":"v1","hooks":[]}` {
		t.Fatalf("the owner's file was changed: %s", data)
	}
}

// The global hook file is shared by every AgentRelay of the owner. A start
// from another data directory (a test's serve with the real home) leaves a
// working file of another AgentRelay alone, rewrites one whose program is
// gone (a deleted go test binary), and a go test binary never writes it.
func TestGlobalHookOtherDataDir(t *testing.T) {
	f := newFixture(t, task.Kiro)
	global := filepath.Join(t.TempDir(), ".kiro", "hooks", HookName+".json")
	other := filepath.Join(t.TempDir(), "Other.app", "Contents", "MacOS", "agentrelay")
	write(t, other, "#!/bin/sh\n")
	write(t, global, string(HookContent(other)))
	h := Hooks{DB: f.db, Executable: appExe, Global: global}
	if err := h.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(global); string(data) != string(HookContent(other)) {
		t.Fatalf("another AgentRelay's working hook was rewritten: %s", data)
	}
	if prog, ok := HookProgram(HookContent(other)); !ok || prog != other {
		t.Fatalf("program %q %v", prog, ok)
	}
	if prog, ok := HookProgram(HookContent(appExe)); !ok || prog != appExe {
		t.Fatalf("quoted program %q %v", prog, ok)
	}
	// A test binary: never written, by Refresh or Write.
	testBin := filepath.Join(os.TempDir(), "go-build3161996163", "b001", "agentrelay.test")
	tb := Hooks{DB: f.db, Executable: testBin, Global: global}
	os.Remove(other)
	if err := tb.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := tb.Write(f.ctx); err == nil {
		t.Fatal("a go test binary was written into the hook")
	}
	if data, _ := os.ReadFile(global); string(data) != string(HookContent(other)) {
		t.Fatalf("a test binary rewrote the hook: %s", data)
	}
	// The program is gone (here: the other app was deleted): the real app
	// puts itself in.
	if err := h.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(global); string(data) != string(HookContent(appExe)) {
		t.Fatalf("a hook to a missing program was left: %s", data)
	}
	// A deleted go test binary in the file, as found on 12-17: rewritten.
	write(t, global, string(HookContent(testBin)))
	f.sql(`UPDATE ops_state SET ide_hook_global=0`)
	if err := h.Refresh(f.ctx); err != nil {
		t.Fatal(err)
	}
	if data, _ := os.ReadFile(global); string(data) != string(HookContent(appExe)) {
		t.Fatalf("a hook to a test binary was left: %s", data)
	}
}
