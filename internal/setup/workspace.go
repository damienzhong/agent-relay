package setup

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"golang.org/x/sys/unix"

	"agentrelay/internal/executor"
	"agentrelay/internal/plaincopy"
	"agentrelay/internal/worktree"
)

// FolderInfo is a folder the owner picked, analysed before 「用这个文件夹」
// adds it (R2.4).
type FolderInfo struct {
	Path     string `json:"path"` // real path
	Name     string `json:"name"`
	Taken    bool   `json:"name_taken"` // another live workspace has the name
	Detected string `json:"detected"`   // git or plain
	// GitMissing: the folder is a git work tree but no usable git was found
	// (or no branch to call default), so it counts as a plain folder.
	GitMissing    bool     `json:"git_missing,omitempty"`
	Branches      []string `json:"branches,omitempty"`
	DefaultBranch string   `json:"default_branch,omitempty"` // "" means the owner chooses
	TreatAsPlain  bool     `json:"treat_as_plain"`
	Measured      bool     `json:"measured"`
	Files         int      `json:"files"`
	Bytes         int64    `json:"bytes"`
	TooBig        bool     `json:"too_big"`
	ICloud        bool     `json:"icloud"`
	Duplicate     bool     `json:"duplicate"` // already added
	Result        Result   `json:"result"`
}

// Kind is the kind the folder would be added as.
func (f FolderInfo) Kind() string {
	if f.Detected == KindGit && !f.TreatAsPlain {
		return KindGit
	}
	return KindPlain
}

var folderLabels = [][2]string{
	{"rw", "文件夹可以读写"},
	{"access", "后台运行时也能访问"},
	{"record", "准备好改动记录"},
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
// and lists its local branches. All calls are hardened like the worktree
// package's (GIT_DIR=<dir>/.git, no fsmonitor, no hooks).
func (s *Service) gitBranches(ctx context.Context, git, dir string) ([]string, bool) {
	if fi, err := os.Lstat(filepath.Join(dir, ".git")); err != nil || !fi.IsDir() {
		return nil, false
	}
	repo := worktree.Repo{Dir: dir, Git: git}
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

// nameTaken reports whether a live workspace other than except has name
// (compared without case, as /ws reads it).
func (s *Service) nameTaken(ctx context.Context, name string, except int64) (bool, error) {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace WHERE removed_at IS NULL AND id<>? AND lower(name)=lower(?)`,
		except, name).Scan(&n)
	return n > 0, err
}

// AnalyseFolder checks a picked folder: real path, read and write access,
// a real read from the background, git or plain (default branch, size
// limit), iCloud, and the name.
func (s *Service) AnalyseFolder(ctx context.Context, picked string, treatAsPlain bool) (FolderInfo, error) {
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
	f := FolderInfo{Path: real, Name: filepath.Base(real), Detected: KindPlain, TreatAsPlain: treatAsPlain,
		ICloud: inICloud(s.cfg.Home, real)}
	if !validName(f.Name) {
		f.Name = "folder"
	}
	var dup int
	if err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace WHERE removed_at IS NULL AND real_path=?`, real).Scan(&dup); err != nil {
		return f, err
	}
	f.Duplicate = dup > 0
	if f.Taken, err = s.nameTaken(ctx, f.Name, 0); err != nil {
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
	if f.Kind() == KindPlain {
		st, err := plaincopy.Measure(real)
		if err != nil {
			f.Result = res(2, Fail, "folder_unreadable")
			return f, nil
		}
		f.Measured, f.Files, f.Bytes, f.TooBig = true, st.Files, st.Bytes, st.OverLimit()
		if f.TooBig {
			f.Result = res(2, Fail, "folder_too_large")
			f.Result.Items[2].Detail = fmt.Sprintf("%d 个文件，%s；上限 %d 个文件、%s", st.Files, humanBytes(st.Bytes),
				plaincopy.MaxFiles, humanBytes(plaincopy.MaxBytes))
			return f, nil
		}
	}
	f.Result = res(len(folderLabels), Pass, "")
	if f.Kind() == KindGit {
		f.Result.Items[2].Detail = "git 仓库：任务在单独的分支上做"
	} else {
		f.Result.Items[2].Detail = fmt.Sprintf("普通文件夹：%d 个文件，%s", f.Files, humanBytes(f.Bytes))
	}
	return f, nil
}

func humanBytes(n int64) string {
	switch {
	case n >= 1e9:
		return fmt.Sprintf("%.1f GB", float64(n)/1e9)
	case n >= 1e6:
		return fmt.Sprintf("%.1f MB", float64(n)/1e6)
	case n >= 1e3:
		return fmt.Sprintf("%.1f KB", float64(n)/1e3)
	}
	return fmt.Sprintf("%d 字节", n)
}

// Workspace is a live workspace row.
type Workspace struct {
	ID            int64  `json:"id"`
	Name          string `json:"name"`
	Path          string `json:"path"`
	Detected      string `json:"detected"`
	TreatAsPlain  bool   `json:"treat_as_plain"`
	Kind          string `json:"kind"`
	DefaultBranch string `json:"default_branch,omitempty"`
	Files         int64  `json:"files,omitempty"`
	Bytes         int64  `json:"bytes,omitempty"`
	ICloud        bool   `json:"icloud"`
}

// ErrWorkspace is a workspace change the owner has to correct (a taken
// name, a folder added twice, a folder over the size limit).
type ErrWorkspace struct{ Reason string }

func (e ErrWorkspace) Error() string { return "setup: " + e.Reason }

// AddFolder adds the analysed folder with the owner's name and branch. The
// login shell's PATH is recorded again and stored on the workspace.
func (s *Service) AddFolder(ctx context.Context, f FolderInfo, name, branch string) (int64, error) {
	if f.Result.Failure() != nil {
		return 0, ErrWorkspace{"这个文件夹没通过检查"}
	}
	if f.Duplicate {
		return 0, ErrWorkspace{"这个文件夹已经添加过了"}
	}
	if !validName(name) {
		return 0, ErrWorkspace{"名字不能为空，也不能含有 / 或换行"}
	}
	kind := f.Kind()
	var def sql.NullString
	if f.Detected == KindGit {
		if branch == "" {
			branch = f.DefaultBranch
		}
		if !contains(f.Branches, branch) {
			if kind == KindGit {
				return 0, ErrWorkspace{"请选一个默认分支"}
			}
			branch = ""
		}
		def = sql.NullString{String: branch, Valid: branch != ""}
	}
	path, _ := s.recordLoginShell(ctx)
	var files, bytes sql.NullInt64
	if kind == KindPlain && f.Measured {
		files, bytes = sql.NullInt64{Int64: int64(f.Files), Valid: true}, sql.NullInt64{Int64: f.Bytes, Valid: true}
	}
	var id int64
	err := s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace WHERE removed_at IS NULL AND lower(name)=lower(?)`, name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrWorkspace{"已经有一个叫「" + name + "」的工作文件夹，换个名字"}
		}
		res, err := tx.ExecContext(ctx, `INSERT INTO workspace (name, real_path, detected_kind, treat_as_plain, kind, default_branch,
			copy_root, login_path, build_cache_dir, plain_file_count, plain_total_bytes, added_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, name, f.Path, f.Detected, boolInt(f.TreatAsPlain && f.Detected == KindGit), kind, def,
			s.cfg.DataDir, path, executor.CacheDir(s.cfg.DataDir), files, bytes, s.nowMs())
		if err != nil {
			if strings.Contains(err.Error(), "UNIQUE") {
				return ErrWorkspace{"这个文件夹已经添加过了"}
			}
			return err
		}
		id, err = res.LastInsertId()
		return err
	})
	return id, err
}

// Workspaces lists the live workspaces in the order they were added.
func (s *Service) Workspaces(ctx context.Context) ([]Workspace, error) {
	rows, err := s.db.QueryContext(ctx, `SELECT id, name, real_path, detected_kind, treat_as_plain, kind, COALESCE(default_branch, ''),
		COALESCE(plain_file_count, 0), COALESCE(plain_total_bytes, 0) FROM workspace WHERE removed_at IS NULL ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Workspace
	for rows.Next() {
		var w Workspace
		var plain int
		if err := rows.Scan(&w.ID, &w.Name, &w.Path, &w.Detected, &plain, &w.Kind, &w.DefaultBranch, &w.Files, &w.Bytes); err != nil {
			return nil, err
		}
		w.TreatAsPlain = plain == 1
		w.ICloud = inICloud(s.cfg.Home, w.Path)
		out = append(out, w)
	}
	return out, rows.Err()
}

// liveKinds are the kinds of the live workspaces.
func (s *Service) liveKinds(ctx context.Context) ([]string, error) {
	ws, err := s.Workspaces(ctx)
	if err != nil {
		return nil, err
	}
	var git, plain bool
	for _, w := range ws {
		git = git || w.Kind == KindGit
		plain = plain || w.Kind == KindPlain
	}
	var out []string
	if git {
		out = append(out, KindGit)
	}
	if plain {
		out = append(out, KindPlain)
	}
	return out, nil
}

// RenameWorkspace gives a live workspace another name.
func (s *Service) RenameWorkspace(ctx context.Context, id int64, name string) error {
	if !validName(name) {
		return ErrWorkspace{"名字不能为空，也不能含有 / 或换行"}
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		var n int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM workspace WHERE removed_at IS NULL AND id<>? AND lower(name)=lower(?)`,
			id, name).Scan(&n); err != nil {
			return err
		}
		if n > 0 {
			return ErrWorkspace{"已经有一个叫「" + name + "」的工作文件夹，换个名字"}
		}
		res, err := tx.ExecContext(ctx, `UPDATE workspace SET name=? WHERE id=? AND removed_at IS NULL`, name, id)
		return oneRow(res, err)
	})
}

// RemoveWorkspace marks a workspace removed; copies and branches stay, and
// its tasks can no longer continue or put back (task.Store.RemoveWorkspace).
func (s *Service) RemoveWorkspace(ctx context.Context, id int64) error {
	if err := s.tasks.RemoveWorkspace(ctx, id); err != nil {
		return err
	}
	if s.cfg.Hooks != nil {
		if err := s.cfg.Hooks.Remove(ctx, id); err != nil {
			s.logf("remove hook file of workspace %d: %v", id, err)
		}
	}
	return nil
}

// SetTreatAsPlain switches a git workspace between git and 「按普通文件夹
// 处理」. To plain the folder is measured against the limit; back to git it
// needs a default branch.
func (s *Service) SetTreatAsPlain(ctx context.Context, id int64, plain bool, branch string) error {
	var path, detected string
	var def sql.NullString
	err := s.db.QueryRowContext(ctx, `SELECT real_path, detected_kind, default_branch FROM workspace WHERE id=? AND removed_at IS NULL`, id).
		Scan(&path, &detected, &def)
	if errors.Is(err, sql.ErrNoRows) {
		return ErrWorkspace{"没有这个工作文件夹"}
	}
	if err != nil {
		return err
	}
	if detected != KindGit {
		return ErrWorkspace{"这个文件夹本来就按普通文件夹处理"}
	}
	if plain {
		st, err := plaincopy.Measure(path)
		if err != nil {
			return err
		}
		if st.OverLimit() {
			return ErrWorkspace{fmt.Sprintf("这个文件夹太大了（%d 个文件，%s），按普通文件夹处理的上限是 %d 个文件、%s",
				st.Files, humanBytes(st.Bytes), plaincopy.MaxFiles, humanBytes(plaincopy.MaxBytes))}
		}
		res, err := s.db.ExecContext(ctx, `UPDATE workspace SET treat_as_plain=1, kind='plain', plain_file_count=?, plain_total_bytes=?
			WHERE id=? AND removed_at IS NULL`, st.Files, st.Bytes, id)
		return oneRow(res, err)
	}
	if branch == "" {
		branch = def.String
	}
	if branch == "" {
		git, ok := s.findGit(ctx)
		if !ok {
			return ErrWorkspace{"这台 Mac 上没有可用的 git"}
		}
		branches, _ := s.gitBranches(ctx, git, path)
		if branch = defaultBranch(branches); branch == "" {
			return ErrWorkspace{"请选一个默认分支"}
		}
	}
	res, err := s.db.ExecContext(ctx, `UPDATE workspace SET treat_as_plain=0, kind='git', default_branch=?,
		plain_file_count=NULL, plain_total_bytes=NULL WHERE id=? AND removed_at IS NULL`, branch, id)
	return oneRow(res, err)
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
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
		return ErrWorkspace{"没有这个工作文件夹"}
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
