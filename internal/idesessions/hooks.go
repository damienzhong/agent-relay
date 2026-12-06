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

// The IDE push hook (design「IDE 完成推送」). P38 is not tested yet (does
// Kiro IDE load ~/.kiro/hooks/?), so the hook takes design's fallback: one
// file in every added workspace, written only after the setup page has
// listed the files and the owner agreed. The plain copy leaves the file
// out (scheduler copies.go) and git repositories exclude it locally.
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
	return h.Name == HookName && strings.HasSuffix(h.Action.Command, "agentrelay' ide-notify")
}

// Hook file states in a plan.
const (
	HookNew      = "new"      // will be written
	HookOurs     = "ours"     // AgentRelay's file is there (rewritten with the current location)
	HookConflict = "conflict" // another file or link has that name: left alone, nothing written
)

// HookPlan is one workspace in what the setup page shows before writing
// (R9.3: which folder gets which file).
type HookPlan struct {
	WorkspaceID int64
	Workspace   string // its name
	Folder      string // its real path
	File        string // <Folder>/.kiro/hooks/agentrelay-ide-done.json
	// Exclude is <Folder>/.git/info/exclude when the folder is a git
	// repository (a .git directory): the line HookFile goes there.
	Exclude string
	State   string // HookNew, HookOurs or HookConflict
}

// Hooks writes and removes the hook files. It is for the setup page (task
// 15): Plan before 开启 to list the files, Write after the owner agreed
// (also for a workspace added while the push is on, and again when the
// app moved), Remove on 关闭 and when a workspace is removed.
type Hooks struct {
	DB *sql.DB
	// Executable is agentrelay at the app's actual location (app.Deps).
	Executable string
}

type hookWorkspace struct {
	id     int64
	name   string
	folder string
}

// workspaces returns the workspaces with the given IDs, or every live one
// (all: also removed ones that still have the hook written).
func (h Hooks) workspaces(ctx context.Context, ids []int64, written bool) ([]hookWorkspace, error) {
	query := `SELECT id, name, real_path FROM workspace WHERE removed_at IS NULL ORDER BY id`
	if written {
		query = `SELECT id, name, real_path FROM workspace WHERE removed_at IS NULL OR ide_hook_written=1 ORDER BY id`
	}
	rows, err := h.DB.QueryContext(ctx, query)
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
		if err := rows.Scan(&w.id, &w.name, &w.folder); err != nil {
			return nil, err
		}
		if len(ids) == 0 || want[w.id] {
			out = append(out, w)
		}
	}
	return out, rows.Err()
}

// Plan lists what Write would do for the given workspaces (none: every
// added one).
func (h Hooks) Plan(ctx context.Context, ids ...int64) ([]HookPlan, error) {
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
	p := HookPlan{WorkspaceID: w.id, Workspace: w.name, Folder: w.folder, File: filepath.Join(w.folder, HookFile), State: HookNew}
	if fi, err := os.Lstat(filepath.Join(w.folder, ".git")); err == nil && fi.IsDir() {
		p.Exclude = filepath.Join(w.folder, ".git", "info", "exclude")
	}
	switch fi, err := os.Lstat(p.File); {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil || !fi.Mode().IsRegular():
		p.State = HookConflict
	default:
		if data, err := os.ReadFile(p.File); err == nil && ours(data) {
			p.State = HookOurs
		} else {
			p.State = HookConflict
		}
	}
	for _, dir := range []string{".kiro", ".kiro/hooks"} { // never write through a link
		if fi, err := os.Lstat(filepath.Join(w.folder, dir)); err == nil && !fi.IsDir() {
			p.State = HookConflict
		}
	}
	return p
}

// Write writes the hook file in the given workspaces (none: every added
// one) and, in git repositories, adds HookFile to .git/info/exclude. A
// workspace in conflict is skipped; the returned plans say what happened.
// workspace.ide_hook_written is set before the file exists, so a plain
// copy never picks the file up.
func (h Hooks) Write(ctx context.Context, ids ...int64) ([]HookPlan, error) {
	if !filepath.IsAbs(h.Executable) {
		return nil, errors.New("idesessions: Hooks.Executable must be an absolute path")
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
		if _, err := h.DB.ExecContext(ctx, `UPDATE workspace SET ide_hook_written=1 WHERE id=?`, w.id); err != nil {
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

// Refresh rewrites AgentRelay's hook files that point to another location
// of agentrelay (the app was moved).
func (h Hooks) Refresh(ctx context.Context) error {
	rows, err := h.DB.QueryContext(ctx, `SELECT id FROM workspace WHERE removed_at IS NULL AND ide_hook_written=1`)
	if err != nil {
		return err
	}
	ids, err := scanIDs(rows)
	if err != nil || len(ids) == 0 { // no IDs would mean every workspace below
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
			stale = append(stale, w.id)
		}
	}
	if len(stale) == 0 {
		return nil
	}
	_, err = h.Write(ctx, stale...)
	return err
}

// Remove deletes AgentRelay's hook files and the exclude line it added in
// the given workspaces (none: every workspace that has the hook, removed
// ones too). Everything else in the folder and in .git/info/exclude stays
// as it is; a hook file the owner changed is left alone.
func (h Hooks) Remove(ctx context.Context, ids ...int64) error {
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
		if _, err := h.DB.ExecContext(ctx, `UPDATE workspace SET ide_hook_written=0 WHERE id=?`, w.id); err != nil {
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
