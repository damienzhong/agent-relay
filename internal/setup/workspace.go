package setup

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"agentrelay/internal/executor"
	"agentrelay/internal/gitrepo"
)

// FolderInfo is a folder the owner picked, analysed before 「用这个文件夹」
// adds it (R2.4): as a new workspace of Executor, or (Into) as one more
// folder of a Kiro workspace.
type FolderInfo struct {
	Executor string `json:"executor"`       // kiro or codex
	Into     int64  `json:"into,omitempty"` // the workspace it is added to; 0 for a new workspace
	Path     string `json:"path"`           // real path
	Name     string `json:"name"`
	Taken    bool   `json:"name_taken"` // another live workspace of Executor has the name
	Detected string `json:"detected"`   // git or plain
	// GitMissing: the folder is a git work tree but no usable git was found
	// (or no branch to call default), so it counts as a plain folder.
	GitMissing    bool     `json:"git_missing,omitempty"`
	Branches      []string `json:"branches,omitempty"`
	DefaultBranch string   `json:"default_branch,omitempty"` // "" means the owner chooses
	ICloud        bool     `json:"icloud"`
	Duplicate     bool     `json:"duplicate"` // already in a workspace of Executor
	Result        Result   `json:"result"`
}

// Kind is the kind the folder would be added as: git when it is a git
// work tree with a usable git and a local branch, plain otherwise.
func (f FolderInfo) Kind() string { return f.Detected }

var folderLabels = [][2]string{
	{"rw", "文件夹可以读写"},
	{"access", "后台运行时也能访问"},
	{"record", "看清是 git 仓库还是普通文件夹"},
}

// run runs a program for setup's own checks; tests observe every program
// started this way.
func (s *Service) run(ctx context.Context, timeout time.Duration, dir, path string, args, env []string) (cmdResult, error) {
	if s.observe != nil {
		s.observe(path)
	}
	return runCmd(ctx, timeout, dir, path, args, env)
}

// findGit returns a usable git without ever starting /usr/bin/git when the
// command line developer tools are missing (that shim opens an install
// dialog): `xcode-select -p` first, then a git in the recorded PATH that is
// not the shim.
func (s *Service) findGit(ctx context.Context) (string, bool) {
	res, err := s.run(ctx, 10*time.Second, "/", s.cfg.XcodeSelect, []string{"-p"}, []string{"PATH=" + basePath, "HOME=" + s.cfg.Home})
	if err == nil && res.Exit == 0 && strings.TrimSpace(res.Stdout) != "" {
		return "/usr/bin/git", true
	}
	for _, dir := range filepath.SplitList(s.loginPath()) {
		if dir == "" || !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, "git")
		real, err := filepath.EvalSymlinks(p)
		if err != nil || real == "/usr/bin/git" || filepath.Dir(real) == "/usr/bin" {
			continue
		}
		if fi, err := os.Stat(real); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p, true
		}
	}
	return "", false
}

// gitBranches reports whether dir is the root of a non-bare git work tree
// and lists its local branches. All calls are hardened (internal/gitrepo:
// GIT_DIR=<dir>/.git, no fsmonitor, no hooks).
func (s *Service) gitBranches(ctx context.Context, git, dir string) ([]string, bool) {
	if fi, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
		return nil, false
	}
	repo := gitrepo.Repo{Dir: dir, Git: git}
	out := func(args ...string) (string, bool) {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := repo.Command(ctx, false, nil, args...)
		if s.observe != nil {
			s.observe(cmd.Path)
		}
		b, err := cmd.Output()
		return strings.TrimSpace(string(b)), err == nil
	}
	if bare, ok := out("rev-parse", "--is-bare-repository"); !ok || bare != "false" {
		return nil, false
	}
	refs, ok := out("for-each-ref", "--format=%(refname:short)", "refs/heads")
	if !ok {
		return nil, false
	}
	var branches []string
	for _, b := range strings.Split(refs, "\n") {
		if b = strings.TrimSpace(b); b != "" {
			branches = append(branches, b)
		}
	}
	return branches, true
}

// defaultBranch picks main or master when exactly one exists locally.
func defaultBranch(branches []string) string {
	var main, master bool
	for _, b := range branches {
		main = main || b == "main"
		master = master || b == "master"
	}
	switch {
	case main && !master:
		return "main"
	case master && !main:
		return "master"
	}
	return ""
}

// inICloud reports whether path is synced by iCloud Drive: under Mobile
// Documents, or on the Desktop or in Documents when those are synced.
func inICloud(home, path string) bool {
	mobile := filepath.Join(home, "Library", "Mobile Documents")
	if within(path, mobile) {
		return true
	}
	for _, d := range []string{"Desktop", "Documents"} {
		if within(path, filepath.Join(home, d)) {
			if _, err := os.Lstat(filepath.Join(mobile, "com~apple~CloudDocs", d)); err == nil {
				return true
			}
		}
	}
	return false
}

func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != ".." && !strings.HasPrefix(rel, "../")
}

// readOnce really reads the folder from this process (design: the panel's
// grant belongs to the GUI process, so the background checks itself): it
// lists the folder and reads from its first regular file.
func readOnce(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, e := range entries {
		if e.Type().IsRegular() {
			f, err := os.Open(filepath.Join(dir, e.Name()))
			if err != nil {
				return err
			}
			_, err = f.Read(make([]byte, 1))
			f.Close()
			if err != nil && !errors.Is(err, io.EOF) {
				return err
			}
			break
		}
	}
	return nil
}

func validName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= 64 &&
		!strings.ContainsAny(name, "/\x00\n\r\t") && strings.TrimSpace(name) == name
}

// querier is a database or a transaction.
type querier interface {
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// nameTaken reports whether a live workspace of exec other than except has
// name (compared without case, as /ws reads it).
func nameTaken(ctx context.Context, q querier, exec, name string, except int64) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace WHERE removed_at IS NULL AND executor=? AND id<>? AND lower(name)=lower(?)`,
		exec, except, name).Scan(&n)
	return n > 0, err
}

// folderTaken reports whether a live folder of a live workspace of exec has
// the real path (design: 同一执行器里未移除的文件夹真实路径唯一; Kiro and
// Codex may each add the same folder).
func folderTaken(ctx context.Context, q querier, exec, real string) (bool, error) {
	var n int
	err := q.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_root r JOIN workspace w ON w.id = r.workspace_id
		WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND w.executor=? AND r.real_path=?`, exec, real).Scan(&n)
	return n > 0, err
}

func validExecutor(exec string) bool {
	return exec == Kiro || exec == Codex || exec == Claude || exec == Custom
}

// AnalyseFolder checks a picked folder for a workspace of exec (into: one
// more folder of that Kiro workspace): real path, read and write access,
// a real read from the background, git or plain (default branch), iCloud,
// and the name. Tasks work in the folder itself, so there is no size
// limit.
func (s *Service) AnalyseFolder(ctx context.Context, picked, exec string, into int64) (FolderInfo, error) {
	real, err := filepath.EvalSymlinks(picked)
	if err != nil {
		return FolderInfo{}, err
	}
	real = filepath.Clean(real)
	fi, err := os.Stat(real)
	if err != nil {
		return FolderInfo{}, err
	}
	if !fi.IsDir() {
		return FolderInfo{}, errors.New("setup: not a folder")
	}
	f := FolderInfo{Executor: exec, Into: into, Path: real, Name: filepath.Base(real), Detected: KindPlain,
		ICloud: inICloud(s.cfg.Home, real)}
	if !validName(f.Name) {
		f.Name = "folder"
	}
	if f.Duplicate, err = folderTaken(ctx, s.db, exec, real); err != nil {
		return f, err
	}
	if f.Taken, err = nameTaken(ctx, s.db, exec, f.Name, 0); err != nil {
		return f, err
	}
	res := func(upTo int, st Status, code string) Result {
		return Result{At: s.nowMs(), Items: chain(folderLabels, upTo, st, code)}
	}
	if unix.Access(real, unix.R_OK|unix.X_OK) != nil {
		f.Result = res(0, Fail, "folder_not_readable")
		return f, nil
	}
	if unix.Access(real, unix.W_OK) != nil {
		f.Result = res(0, Fail, "folder_not_writable")
		return f, nil
	}
	if err := readOnce(real); err != nil {
		f.Result = res(1, Fail, "folder_access_denied")
		f.Result.Items[1].Detail = "后台进程读这个文件夹时被拒绝"
		return f, nil
	}
	if _, err := os.Lstat(filepath.Join(real, ".git")); err == nil {
		if git, ok := s.findGit(ctx); !ok {
			f.GitMissing = true
		} else if branches, ok := s.gitBranches(ctx, git, real); !ok || len(branches) == 0 {
			f.GitMissing = !ok
		} else {
			f.Detected, f.Branches, f.DefaultBranch = KindGit, branches, defaultBranch(branches)
		}
	}
	f.Result = res(len(folderLabels), Pass, "")
	if f.Kind() == KindGit {
		f.Result.Items[2].Detail = "git 仓库：AI 直接在当前检出的分支上改"
	} else {
		f.Result.Items[2].Detail = "普通文件夹：AI 直接改这里的文件"
	}
	return f, nil
}

// Workspace is a live workspace of one executor.
type Workspace struct {
	ID       int64    `json:"id"`
	Executor string   `json:"executor"`
	Name     string   `json:"name"`
	Folders  []Folder `json:"folders"` // in the order they were added; the first is the working directory
}

// Folder is a live folder of a workspace.
type Folder struct {
	ID            int64  `json:"id"`
	Path          string `json:"path"`
	Kind          string `json:"kind"`
	DefaultBranch string `json:"default_branch,omitempty"`
	ICloud        bool   `json:"icloud"`
	// Config are the Kiro hook and MCP configuration files of the first
	// folder of a Kiro workspace, for the owner to read and let run.
	Config []ConfigFile `json:"config,omitempty"`
}

// ErrWorkspace is a workspace change the owner has to correct (a taken
// name, a folder added twice).
type ErrWorkspace struct{ Reason string }

func (e ErrWorkspace) Error() string { return "setup: " + e.Reason }

// Owner is the reason in the owner's words, for replies in the chat.
func (e ErrWorkspace) Owner() string { return e.Reason }

// folderBranch checks the owner's branch for an analysed folder and
// returns the default branch to store (NULL for a plain folder).
func folderBranch(f FolderInfo, branch string) (sql.NullString, error) {
	if f.Result.Failure() != nil {
		return sql.NullString{}, ErrWorkspace{"这个文件夹没通过检查"}
	}
	if f.Detected != KindGit {
		return sql.NullString{}, nil
	}
	if branch == "" {
		branch = f.DefaultBranch
	}
	if !contains(f.Branches, branch) {
		return sql.NullString{}, ErrWorkspace{"请选一个默认分支"}
	}
	return sql.NullString{String: branch, Valid: true}, nil
}

// insertFolder adds f to workspace ws as its next folder. The login
// shell's PATH (recorded just before) is stored on it.
func (s *Service) insertFolder(ctx context.Context, tx *sql.Tx, ws int64, f FolderInfo, def sql.NullString, path string) (int64, error) {
	if dup, err := folderTaken(ctx, tx, f.Executor, f.Path); err != nil {
		return 0, err
	} else if dup {
		return 0, ErrWorkspace{"这个文件夹已经在 " + displayName(f.Executor) + " 的工作区里了"}
	}
	res, err := tx.ExecContext(ctx, `INSERT INTO workspace_root (workspace_id, ordinal, real_path, kind, default_branch,
		login_path, build_cache_dir, added_at)
		VALUES (?1, (SELECT COALESCE(MAX(ordinal) + 1, 0) FROM workspace_root WHERE workspace_id=?1), ?, ?, ?, ?, ?, ?)`,
		ws, f.Path, f.Kind(), def, path, executor.CacheDir(s.cfg.DataDir), s.nowMs())
	if err != nil {
		return 0, err
	}
	return res.LastInsertId()
}

// AddFolder adds the analysed folder: as a new workspace of f.Executor
// named name, or, with f.Into, as one more folder of that Kiro workspace
// (name is not used then). It returns the workspace ID.
func (s *Service) AddFolder(ctx context.Context, f FolderInfo, name, branch string) (int64, error) {
	if !validExecutor(f.Executor) {
		return 0, ErrWorkspace{"先选好给哪个 AI 助手用"}
	}
	if f.Duplicate {
		return 0, ErrWorkspace{"这个文件夹已经在 " + displayName(f.Executor) + " 的工作区里了"}
	}
	def, err := folderBranch(f, branch)
	if err != nil {
		return 0, err
	}
	if f.Into == 0 && !validName(name) {
		return 0, ErrWorkspace{"名字不能为空，也不能含有 / 或换行"}
	}
	path, _ := s.recordLoginShell(ctx)
	id := f.Into
	err = s.inTx(ctx, func(tx *sql.Tx) error {
		if f.Into != 0 {
			var exec string
			err := tx.QueryRowContext(ctx, `SELECT COALESCE(executor, '') FROM workspace WHERE id=? AND removed_at IS NULL`, f.Into).Scan(&exec)
			if errors.Is(err, sql.ErrNoRows) {
				return ErrWorkspace{"没有这个工作区"}
			}
			if err != nil {
				return err
			}
			if exec != Kiro || exec != f.Executor {
				return ErrWorkspace{displayName(exec) + " 的工作区只能有一个文件夹"}
			}
		} else {
			if taken, err := nameTaken(ctx, tx, f.Executor, name, 0); err != nil {
				return err
			} else if taken {
				return ErrWorkspace{"已经有一个叫「" + name + "」的工作区，换个名字"}
			}
			// The single-folder columns are kept from before migration
			// 0004 and not written: placeholders fill the NOT NULL ones.
			res, err := tx.ExecContext(ctx, `INSERT INTO workspace (executor, name, real_path, detected_kind, kind, copy_root, added_at)
				VALUES (?, ?, '', 'plain', 'plain', '', ?)`, f.Executor, name, s.nowMs())
			if err != nil {
				return err
			}
			if id, err = res.LastInsertId(); err != nil {
				return err
			}
		}
		_, err := s.insertFolder(ctx, tx, id, f, def, path)
		return err
	})
	return id, err
}

// Workspaces lists the live workspaces of exec ("" for both executors) in
// the order they were added, each with its live folders.
func (s *Service) Workspaces(ctx context.Context, exec string) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT w.id, w.executor, w.name, r.id, r.real_path, r.kind, COALESCE(r.default_branch, '')
		FROM workspace w JOIN workspace_root r ON r.workspace_id = w.id
		WHERE w.removed_at IS NULL AND r.removed_at IS NULL AND w.executor IS NOT NULL AND (?1 = '' OR w.executor = ?1)
		ORDER BY w.id, r.ordinal`, exec)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var f Folder
		if err := rows.Scan(&w.ID, &w.Executor, &w.Name, &f.ID, &f.Path, &f.Kind, &f.DefaultBranch); err != nil {
			return nil, err
		}
		f.ICloud = inICloud(s.cfg.Home, f.Path)
		if n := len(out); n > 0 && out[n-1].ID == w.ID {
			out[n-1].Folders = append(out[n-1].Folders, f)
			continue
		}
		w.Folders = []Folder{f}
		out = append(out, w)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	var trusted map[string]string
	for i := range out {
		if out[i].Executor != Kiro {
			continue
		}
		if trusted == nil {
			var err error
			if trusted, err = s.trustedConfig(ctx); err != nil {
				return nil, err
			}
		}
		out[i].Folders[0].Config = configFiles(out[i].Folders[0].Path, trusted)
	}
	return out, nil
}

// RenameWorkspace gives a live workspace another name, unique among its
// executor's workspaces.
func (s *Service) RenameWorkspace(ctx context.Context, id int64, name string) error {
	if !validName(name) {
		return ErrWorkspace{"名字不能为空，也不能含有 / 或换行"}
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var exec string
		err := tx.QueryRowContext(ctx, `SELECT COALESCE(executor, '') FROM workspace WHERE id=? AND removed_at IS NULL`, id).Scan(&exec)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrWorkspace{"没有这个工作区"}
		}
		if err != nil {
			return err
		}
		if taken, err := nameTaken(ctx, tx, exec, name, id); err != nil {
			return err
		} else if taken {
			return ErrWorkspace{"已经有一个叫「" + name + "」的工作区，换个名字"}
		}
		res, err := tx.ExecContext(ctx, `UPDATE workspace SET name=? WHERE id=? AND removed_at IS NULL`, name, id)
		return oneRow(res, err)
	})
}

// RemoveWorkspace marks a workspace removed; its folders are not touched,
// and its tasks can no longer continue (task.Store.RemoveWorkspace).
func (s *Service) RemoveWorkspace(ctx context.Context, id int64) error {
	folders, err := s.folderIDs(ctx, `workspace_id=?`, id)
	if err != nil {
		return err
	}
	if err := s.tasks.RemoveWorkspace(ctx, id); err != nil {
		return err
	}
	s.removeHooks(ctx, folders)
	return nil
}

// RemoveFolder takes a folder out of a Kiro workspace, which keeps at
// least one; the folder's files are not touched. The workspace's tasks go
// on in its other folders.
func (s *Service) RemoveFolder(ctx context.Context, workspaceID, folderID int64) error {
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace_root r JOIN workspace w ON w.id = r.workspace_id
			WHERE w.id=? AND w.removed_at IS NULL AND r.removed_at IS NULL`, workspaceID).Scan(&n); err != nil {
			return err
		}
		if n <= 1 {
			return ErrWorkspace{"工作区至少要留一个文件夹；不用这个工作区了，就移除整个工作区"}
		}
		res, err := tx.ExecContext(ctx, `UPDATE workspace_root SET removed_at=? WHERE id=? AND workspace_id=? AND removed_at IS NULL`,
			s.nowMs(), folderID, workspaceID)
		return oneRow(res, err)
	})
	if err != nil {
		return err
	}
	s.removeHooks(ctx, []int64{folderID})
	return nil
}

func (s *Service) folderIDs(ctx context.Context, where string, args ...any) ([]int64, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id FROM workspace_root WHERE `+where, args...)
	if err != nil {
		return nil, err
	}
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

// removeHooks removes the IDE completion hook files of folders that are
// no longer added.
func (s *Service) removeHooks(ctx context.Context, folders []int64) {
	if s.cfg.Hooks == nil || len(folders) == 0 {
		return
	}
	if err := s.cfg.Hooks.Remove(ctx, folders...); err != nil {
		s.logf("remove hook files of folders %v: %v", folders, err)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func oneRow(res sql.Result, err error) error {
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n != 1 {
		return ErrWorkspace{"没有这个工作区"}
	}
	return nil
}

// inTx runs fn in a write transaction (store.Open sets BEGIN IMMEDIATE).
func (s *Service) inTx(ctx context.Context, fn func(tx *sql.Tx) error) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}
