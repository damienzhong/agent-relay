package idesessions

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
)

// The IDE push hook (design「IDE 完成推送」), written only after the setup
// page has listed the file and the owner agreed. Kiro IDE loads the hooks
// in ~/.kiro/hooks/ for every workspace (P38: a hook there runs next to the
// workspace's copy of it), so with Hooks.Global the hook is that one file;
// kiro-cli runs with AgentRelay's KIRO_HOME, which has no hooks, so only
// the IDE runs it. Without Global (and from before) it is design's
// fallback: one file in every folder of every Kiro workspace. Git
// repositories exclude that one locally; the Kiro executor's workspace
// check skips it (kiro.IDEHookFile). With Global, the folder files written
// before are replaced by the one file (Refresh).
const (
	HookName = "agentrelay-ide-done"
	// HookFile is the hook's path in a workspace; it is also the line in
	// .git/info/exclude.
	HookFile = ".kiro/hooks/agentrelay-ide-done.json"
)

// HookContent is the hook file for the agentrelay at executable (the app's
// actual location; written again when the app moves).
func HookContent(executable string) []byte {
	v := map[string]any{
		"version": "v1",
		"hooks": []any{map[string]any{
			"name":    HookName,
			"trigger": "Stop",
			"action":  map[string]any{"type": "command", "command": shellQuote(executable) + " ide-notify"},
			"timeout": 10,
		}},
	}
	b, _ := json.MarshalIndent(v, "", "  ")
	return append(b, '\n')
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// HookProgram is the agentrelay a hook file AgentRelay wrote runs (the
// command's quoted program); false when data is not such a file.
func HookProgram(data []byte) (string, bool) {
	if !ours(data) {
		return "", false
	}
	var f struct {
		Hooks []struct {
			Action struct {
				Command string `json:"command"`
			} `json:"action"`
		} `json:"hooks"`
	}
	_ = json.Unmarshal(data, &f)
	q, ok := strings.CutSuffix(f.Hooks[0].Action.Command, " ide-notify")
	if !ok || len(q) < 2 || q[0] != '\'' || q[len(q)-1] != '\'' {
		return "", false
	}
	return strings.ReplaceAll(q[1:len(q)-1], `'\''`, "'"), true
}

// TestProgram reports whether exe is a test binary go test built in a
// temporary folder (…/go-build…/agentrelay.test): a hook must never point
// to one, it is deleted when the test ends.
func TestProgram(exe string) bool {
	return strings.Contains(exe, string(filepath.Separator)+"go-build") || strings.HasSuffix(exe, ".test")
}

// ours reports whether data is a hook file AgentRelay wrote: one hook, its
// name, running agentrelay ide-notify. A file the owner changed is not
// ours any more and is left alone.
func ours(data []byte) bool {
	var f struct {
		Hooks []struct {
			Name   string `json:"name"`
			Action struct {
				Command string `json:"command"`
			} `json:"action"`
		} `json:"hooks"`
	}
	if json.Unmarshal(data, &f) != nil || len(f.Hooks) != 1 {
		return false
	}
	h := f.Hooks[0]
	// agentrelay.test: one a go test wrote (before the tests kept out of
	// the real home), so that a start can repair it.
	return h.Name == HookName && (strings.HasSuffix(h.Action.Command, "/agentrelay' ide-notify") ||
		strings.HasSuffix(h.Action.Command, "/agentrelay.test' ide-notify"))
}

// Hook file states in a plan.
const (
	HookNew      = "new"      // will be written
	HookOurs     = "ours"     // AgentRelay's file is there (rewritten with the current location)
	HookConflict = "conflict" // another file or link has that name: left alone, nothing written
)

// HookPlan is one folder in what the setup page shows before writing
// (R9.3: which folder gets which file).
type HookPlan struct {
	// FolderID is the workspace_root row; 0 for the folder of a workspace
	// from before migration 0004, whose hook can only be removed.
	FolderID    int64
	WorkspaceID int64
	Workspace   string // its name
	Folder      string // its real path
	File        string // <Folder>/.kiro/hooks/agentrelay-ide-done.json
	// Exclude is <Folder>/.git/info/exclude when the folder is a git
	// repository (a .git directory): the line HookFile goes there.
	Exclude string
	State   string // HookNew, HookOurs or HookConflict
}

// Hooks writes and removes the hook files, by folder (workspace_root ID).
// It is for the setup page (task 15): Plan before 开启 to list the files,
// Write after the owner agreed (also for a folder added while the push is
// on, and again when the app moved), Remove on 关闭 and when a workspace
// or a folder is removed.
type Hooks struct {
	DB *sql.DB
	// Executable is agentrelay at the app's actual location (app.Deps).
	Executable string
	// Global is ~/.kiro/hooks/agentrelay-ide-done.json: the one hook file
	// for every workspace. Empty writes a file in every folder instead.
	Global string
}

// GlobalWorkspace is the Workspace of the global hook's plan.
const GlobalWorkspace = "所有工作区（Kiro IDE 的全局 hook）"

// globalPlan is the plan of the global hook file.
func (h Hooks) globalPlan() HookPlan {
	p := HookPlan{Workspace: GlobalWorkspace, File: h.Global, State: fileState(h.Global)}
	hooks := filepath.Dir(h.Global)
	for _, dir := range []string{filepath.Dir(hooks), hooks} { // ~/.kiro, ~/.kiro/hooks: never through a link
		if fi, err := os.Lstat(dir); err == nil && !fi.IsDir() {
			p.State = HookConflict
		}
	}
	return p
}

// fileState is HookNew, HookOurs or HookConflict for the hook file at path.
func fileState(path string) string {
	switch fi, err := os.Lstat(path); {
	case errors.Is(err, fs.ErrNotExist):
		return HookNew
	case err != nil || !fi.Mode().IsRegular():
		return HookConflict
	}
	if data, err := os.ReadFile(path); err == nil && ours(data) {
		return HookOurs
	}
	return HookConflict
}

type hookWorkspace struct {
	folderID int64
	id       int64
	name     string
	folder   string
}

// workspaces returns the folders with the given IDs, or every folder of a
// live Kiro workspace (written: also removed folders and workspaces that
// still have the hook written, and the folders of workspaces from before
// migration 0004 with it, whose mark is never cleared).
func (h Hooks) workspaces(ctx context.Context, ids []int64, written bool) ([]hookWorkspace, error) {
	query := `SELECT r.id, w.id, w.name, r.real_path FROM workspace_root r JOIN workspace w ON w.id = r.workspace_id
		WHERE w.executor = 'kiro' AND ((w.removed_at IS NULL AND r.removed_at IS NULL) OR (?1 AND r.ide_hook_written = 1))
		UNION ALL SELECT 0, w.id, w.name, w.real_path FROM workspace w WHERE ?1 AND w.ide_hook_written = 1
			AND NOT EXISTS (SELECT 1 FROM workspace_root r WHERE r.workspace_id = w.id)
		ORDER BY 2, 1`
	rows, err := h.DB.QueryContext(ctx, query, written)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	want := map[int64]bool{}
	for _, id := range ids {
		want[id] = true
	}
	var out []hookWorkspace
	for rows.Next() {
		var w hookWorkspace
		if err := rows.Scan(&w.folderID, &w.id, &w.name, &w.folder); err != nil {
			return nil, err
		}
		if len(ids) == 0 || (w.folderID != 0 && want[w.folderID]) {
			out = append(out, w)
		}
	}
	return out, rows.Err()
}

// Plan lists what Write would do for the given folders (none: every
// folder of the Kiro workspaces).
func (h Hooks) Plan(ctx context.Context, ids ...int64) ([]HookPlan, error) {
	if h.Global != "" && len(ids) == 0 {
		return []HookPlan{h.globalPlan()}, nil
	}
	ws, err := h.workspaces(ctx, ids, false)
	if err != nil {
		return nil, err
	}
	out := make([]HookPlan, 0, len(ws))
	for _, w := range ws {
		out = append(out, plan(w))
	}
	return out, nil
}

func plan(w hookWorkspace) HookPlan {
	p := HookPlan{FolderID: w.folderID, WorkspaceID: w.id, Workspace: w.name, Folder: w.folder, File: filepath.Join(w.folder, HookFile), State: HookNew}
	if fi, err := os.Lstat(filepath.Join(w.folder, ".git")); err == nil && fi.IsDir() {
		p.Exclude = filepath.Join(w.folder, ".git", "info", "exclude")
	}
	p.State = fileState(p.File)
	for _, dir := range []string{".kiro", ".kiro/hooks"} { // never write through a link
		if fi, err := os.Lstat(filepath.Join(w.folder, dir)); err == nil && !fi.IsDir() {
			p.State = HookConflict
		}
	}
	return p
}

// Write writes the hook file in the given folders (none: every folder of
// the Kiro workspaces) and, in git repositories, adds HookFile to
// .git/info/exclude. A folder in conflict is skipped; the returned plans
// say what happened. workspace_root.ide_hook_written is set before the
// file exists.
func (h Hooks) Write(ctx context.Context, ids ...int64) ([]HookPlan, error) {
	if !filepath.IsAbs(h.Executable) {
		return nil, errors.New("idesessions: Hooks.Executable must be an absolute path")
	}
	if TestProgram(h.Executable) {
		return nil, errors.New("idesessions: refusing to point a hook at a go test binary")
	}
	if h.Global != "" {
		return h.writeGlobal(ctx)
	}
	ws, err := h.workspaces(ctx, ids, false)
	if err != nil {
		return nil, err
	}
	var out []HookPlan
	var errs []error
	for _, w := range ws {
		p := plan(w)
		out = append(out, p)
		if p.State == HookConflict {
			continue
		}
		if _, err := h.DB.ExecContext(ctx, `UPDATE workspace_root SET ide_hook_written=1 WHERE id=?`, w.folderID); err != nil {
			return out, err
		}
		if err := writeHook(p.File, HookContent(h.Executable)); err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", w.name, err))
			continue
		}
		if p.Exclude != "" {
			if err := addExclude(p.Exclude); err != nil {
				errs = append(errs, fmt.Errorf("%s: .git/info/exclude: %w", w.name, err))
			}
		}
	}
	return out, errors.Join(errs...)
}

// writeGlobal writes the global hook file (unless another file has its
// name) and takes out the folder files written before it, so the push
// comes once. The folder files stay when the global one could not be
// written.
func (h Hooks) writeGlobal(ctx context.Context) ([]HookPlan, error) {
	p := h.globalPlan()
	if p.State == HookConflict {
		return []HookPlan{p}, nil
	}
	if err := writeHook(p.File, HookContent(h.Executable)); err != nil {
		return []HookPlan{p}, err
	}
	// From now on this data directory keeps the global file up to date.
	if _, err := h.DB.ExecContext(ctx, `UPDATE ops_state SET ide_hook_global=1`); err != nil {
		return []HookPlan{p}, err
	}
	return []HookPlan{p}, h.removeFolders(ctx)
}

// Refresh rewrites AgentRelay's hook files that point to another location
// of agentrelay (the app was moved). With Global, folder files written
// before become the global one.
//
// The global file is shared by every AgentRelay of the owner (a test's
// too, which runs with its own data directory): it is rewritten only when
// this data directory wrote it or folder files before it, or when the
// program it points to is gone; a go test binary never writes it.
func (h Hooks) Refresh(ctx context.Context) error {
	if TestProgram(h.Executable) {
		return nil
	}
	if h.Global != "" {
		var n, mine int
		if err := h.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_root WHERE ide_hook_written=1`).Scan(&n); err != nil {
			return err
		}
		if err := h.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(ide_hook_global),0) FROM ops_state`).Scan(&mine); err != nil {
			return err
		}
		p := h.globalPlan()
		if n == 0 && p.State != HookOurs {
			return nil // not written yet: the owner confirms it on the setup page
		}
		data, err := os.ReadFile(p.File)
		if n == 0 && err == nil && bytes.Equal(data, HookContent(h.Executable)) {
			if mine == 0 {
				_, err := h.DB.ExecContext(ctx, `UPDATE ops_state SET ide_hook_global=1`)
				return err
			}
			return nil
		}
		if n == 0 && mine == 0 {
			// Another AgentRelay's file: left alone while its program is there.
			if prog, ok := HookProgram(data); ok && !TestProgram(prog) {
				if _, err := os.Stat(prog); err == nil {
					return nil
				}
			}
		}
		_, err = h.writeGlobal(ctx)
		return err
	}
	rows, err := h.DB.QueryContext(ctx, `SELECT r.id FROM workspace_root r JOIN workspace w ON w.id = r.workspace_id
		WHERE w.executor = 'kiro' AND w.removed_at IS NULL AND r.removed_at IS NULL AND r.ide_hook_written=1`)
	if err != nil {
		return err
	}
	ids, err := scanIDs(rows)
	if err != nil || len(ids) == 0 { // no IDs would mean every folder below
		return err
	}
	ws, err := h.workspaces(ctx, ids, false)
	if err != nil {
		return err
	}
	want := HookContent(h.Executable)
	var stale []int64
	for _, w := range ws {
		if data, err := os.ReadFile(filepath.Join(w.folder, HookFile)); err != nil || !bytes.Equal(data, want) {
			stale = append(stale, w.folderID)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	_, err = h.Write(ctx, stale...)
	return err
}

// Remove deletes AgentRelay's hook files and the exclude line it added in
// the given folders (none: every folder that has the hook, removed ones
// too). Everything else in the folder and in .git/info/exclude stays
// as it is; a hook file the owner changed is left alone.
func (h Hooks) Remove(ctx context.Context, ids ...int64) error {
	if h.Global != "" && len(ids) == 0 {
		if p := h.globalPlan(); p.State == HookOurs {
			if err := os.Remove(p.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
		}
		if _, err := h.DB.ExecContext(ctx, `UPDATE ops_state SET ide_hook_global=0`); err != nil {
			return err
		}
	}
	return h.removeFolders(ctx, ids...)
}

// removeFolders is Remove of the folder files.
func (h Hooks) removeFolders(ctx context.Context, ids ...int64) error {
	ws, err := h.workspaces(ctx, ids, true)
	if err != nil {
		return err
	}
	var errs []error
	for _, w := range ws {
		p := plan(w)
		if p.State == HookOurs {
			if err := os.Remove(p.File); err != nil && !errors.Is(err, fs.ErrNotExist) {
				errs = append(errs, fmt.Errorf("%s: %w", w.name, err))
				continue
			}
		}
		if p.Exclude != "" {
			if err := removeExclude(p.Exclude); err != nil {
				errs = append(errs, fmt.Errorf("%s: .git/info/exclude: %w", w.name, err))
			}
		}
		if w.folderID == 0 {
			continue // the old columns are not written: the next Remove looks again, and finds nothing to do
		}
		if _, err := h.DB.ExecContext(ctx, `UPDATE workspace_root SET ide_hook_written=0 WHERE id=?`, w.folderID); err != nil {
			return err
		}
	}
	return errors.Join(errs...)
}

func scanIDs(rows *sql.Rows) ([]int64, error) {
	defer rows.Close()
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

// writeHook writes file atomically (a temporary file in its directory,
// then rename), creating .kiro/hooks when missing.
func writeHook(file string, data []byte) error {
	dir := filepath.Dir(file)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	return replaceFile(file, data, 0o644)
}

// replaceFile writes data to path through a temporary file and a rename.
func replaceFile(path string, data []byte, mode os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	name := tmp.Name()
	defer os.Remove(name)
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(mode); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(name, path)
}

// excludeFile reads .git/info/exclude; a missing file is empty. A link or
// special file is refused.
func excludeFile(path string) ([]byte, os.FileMode, error) {
	fi, err := os.Lstat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, 0o644, nil
	}
	if err != nil {
		return nil, 0, err
	}
	if !fi.Mode().IsRegular() {
		return nil, 0, errors.New("not a regular file")
	}
	data, err := os.ReadFile(path)
	return data, fi.Mode().Perm(), err
}

func hasLine(data []byte, line string) bool {
	for _, l := range strings.Split(string(data), "\n") {
		if strings.TrimSuffix(l, "\r") == line {
			return true
		}
	}
	return false
}

// addExclude appends HookFile as a line unless the file has it already.
func addExclude(path string) error {
	if fi, err := os.Lstat(filepath.Dir(path)); err == nil && !fi.IsDir() {
		return errors.New(".git/info is not a directory")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	data, mode, err := excludeFile(path)
	if err != nil || hasLine(data, HookFile) {
		return err
	}
	if len(data) > 0 && !bytes.HasSuffix(data, []byte("\n")) {
		data = append(data, '\n')
	}
	return replaceFile(path, append(data, HookFile+"\n"...), mode)
}

// removeExclude takes the HookFile line out and leaves every other byte.
func removeExclude(path string) error {
	data, mode, err := excludeFile(path)
	if err != nil || !hasLine(data, HookFile) {
		return err
	}
	lines := strings.SplitAfter(string(data), "\n")
	var b strings.Builder
	for _, l := range lines {
		if strings.TrimRight(l, "\r\n") == HookFile {
			continue
		}
		b.WriteString(l)
	}
	return replaceFile(path, []byte(b.String()), mode)
}
