package team

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"unicode"
	"unicode/utf8"
)

// The copy of a commit the reviewer works in (版本副本): AgentRelay exports
// the commit (git archive) into the task's folder in the handoff folder,
// once per round. Nothing is ever deleted here: a copy left unfinished by
// a crash stays where it is and the next one gets the next name.

// Limits of one exported copy.
const (
	maxSnapshotFiles = 100000
	maxSnapshotBytes = 2 << 30
)

// snapshotNames are the folders a round's copy may use, in order.
func snapshotNames(w *Work) []string {
	base := filepath.Join(dirOf(w), "snapshot-"+short(w.Version))
	out := []string{base}
	for i := 2; i <= 9; i++ {
		out = append(out, fmt.Sprintf("%s-%d", base, i))
	}
	return out
}

// doneMark is written next to a finished copy: the commit it holds.
func doneMark(rel string) string { return rel + ".done" }

// snapshotOf is the finished copy of w's commit, relative to the handoff
// folder; false when there is none yet.
func snapshotOf(handoff string, w *Work) (string, bool) {
	if handoff == "" {
		return "", false
	}
	if w.SourceKind == "need" && w.Step != nil && w.Step.Kind == StepDevelop {
		_, base := devBase(w.Step)
		return copyAt(handoff, copyNames(w), base)
	}
	if w.SourceKind == "need" && w.Step != nil && w.Step.Kind == StepTest {
		_, sum := testOf(w.Step)
		return copyAt(handoff, copyNames(w), "product:"+sum)
	}
	if w.SourceKind == "need" && w.Step != nil && (w.Step.Kind == StepFix || w.Step.Kind == StepRecheck) {
		return copyAt(handoff, copyNames(w), loopMark(w.Step))
	}
	if w.SourceKind != "commit" {
		return "", false
	}
	return copyAt(handoff, snapshotNames(w), w.Version)
}

// copyAt is the finished copy of commit among names, false when none.
func copyAt(handoff string, names []string, commit string) (string, bool) {
	for _, rel := range names {
		if _, b, _, err := ReadFile(handoff, doneMark(rel)+".txt"); err == nil && strings.TrimSpace(string(b)) == commit {
			if fi, err := os.Lstat(filepath.Join(handoff, rel)); err == nil && fi.IsDir() {
				return rel, true
			}
		}
	}
	return "", false
}

// exportSnapshot makes sure w's commit is exported: the finished copy, or
// a new one in the first free name.
func exportSnapshot(ctx context.Context, env Env, w *Work) (string, error) {
	if rel, ok := snapshotOf(env.Handoff, w); ok {
		return rel, nil
	}
	if w.SourceKind == "need" {
		_, base := devBase(w.Step)
		if from := devFrom(w.Step); from > 0 {
			// A new version after the owner's feedback goes on from the
			// copy of the version the feedback is about.
			prev := stepWork(w, &Step{Kind: StepDevelop, Round: from, Input: w.Step.Input})
			src, ok := copyAt(env.Handoff, copyNames(prev), base)
			if !ok {
				return "", Invalid(fmt.Sprintf("找不到成品第 %d 版的研发副本了，没法接着它做。请恢复它，或取消这个需求后重新提出。", from))
			}
			return cloneAt(ctx, env, src, copyNames(w), base, needDir(w))
		}
		return exportAt(ctx, env, copyNames(w), base, needDir(w))
	}
	return exportAt(ctx, env, snapshotNames(w), w.Version, dirOf(w))
}

// manifestOf is where the SHA-256 of each file of a copy, as exported,
// is kept (next to it, outside it).
func manifestOf(rel string) string { return rel + ".base.txt" }

// exportAt exports commit into the first free name of names (in dir) and
// keeps the manifest of what it wrote.
func exportAt(ctx context.Context, env Env, names []string, commit, dir string) (string, error) {
	if env.Export == nil {
		return "", Invalid("读不到项目的 git，没能导出这个提交。请确认项目是 git 仓库，并且这台 Mac 装了 git。")
	}
	for _, rel := range names {
		dst := filepath.Join(env.Handoff, rel)
		if _, err := os.Lstat(dst); err == nil {
			continue // taken (an unfinished copy stays as it is)
		} else if !os.IsNotExist(err) {
			return "", err
		}
		if err := walk(env.Handoff, rel, true); err != nil {
			return "", err
		}
		if err := os.Mkdir(dst, 0o700); err != nil {
			return "", Invalid("没能在任务目录里建版本副本：" + err.Error())
		}
		pr, pw := io.Pipe()
		done := make(chan error, 1)
		go func() {
			err := env.Export(ctx, commit, pw)
			pw.CloseWithError(err)
			done <- err
		}()
		manifest := map[string]string{}
		xerr := extract(pr, dst, manifest)
		if xerr == nil {
			// The archive's padding after its end marker.
			_, _ = io.Copy(io.Discard, io.LimitReader(pr, 1<<20))
		}
		pr.CloseWithError(errors.New("stopped"))
		gerr := <-done
		if xerr != nil {
			return "", Invalid("没能导出提交 " + short(commit) + "：" + xerr.Error())
		}
		if gerr != nil {
			return "", Invalid("没能导出提交 " + short(commit) + "：" + gerr.Error())
		}
		if b, err := json.Marshal(manifest); err == nil {
			if _, _, err := Publish(env.Handoff, manifestOf(rel), b); err != nil {
				return "", err
			}
		}
		if _, _, err := Publish(env.Handoff, doneMark(rel)+".txt", []byte(commit+"\n")); err != nil {
			return "", err
		}
		return rel, nil
	}
	return "", Invalid("任务目录里留着好几份没导出完的副本，请检查 " + filepath.Join(env.Handoff, dir) + " 后重新核对。")
}

// extract writes a tar stream under dst, a new empty folder: folders and
// regular files only, then the links that stay inside dst (written last,
// so no file is written through one). Absolute names, ".." and other
// entry types are skipped.
func extract(r io.Reader, dst string, manifest map[string]string) error {
	tr := tar.NewReader(r)
	type link struct{ name, target string }
	var links []link
	files, size := 0, int64(0)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return err
		}
		name := filepath.Clean(strings.TrimPrefix(h.Name, "./"))
		if name == "." || !filepath.IsLocal(name) || h.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		files++
		if files > maxSnapshotFiles {
			return errors.New("这个提交的文件太多（超过 10 万个）")
		}
		path := filepath.Join(dst, name)
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(path, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			size += h.Size
			if size > maxSnapshotBytes {
				return errors.New("这个提交太大（超过 2 GB）")
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
				return err
			}
			mode := os.FileMode(0o644)
			if h.Mode&0o111 != 0 {
				mode = 0o755
			}
			f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, mode)
			if err != nil {
				return err
			}
			hash := sha256.New()
			_, err = io.Copy(io.MultiWriter(f, hash), io.LimitReader(tr, h.Size))
			if manifest != nil {
				manifest[name] = hex.EncodeToString(hash.Sum(nil))
			}
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return err
			}
		case tar.TypeSymlink:
			target := filepath.Join(filepath.Dir(name), h.Linkname)
			if !filepath.IsAbs(h.Linkname) && filepath.IsLocal(target) {
				links = append(links, link{name, h.Linkname})
			}
		}
	}
	for _, l := range links {
		path := filepath.Join(dst, l.name)
		// No link is made through another link (a link to the copy's own
		// folder would put this one, and its target, one level higher).
		through := false
		for p := filepath.Dir(path); p != dst && strings.HasPrefix(p, dst+string(filepath.Separator)); p = filepath.Dir(p) {
			if fi, err := os.Lstat(p); err == nil && fi.Mode()&os.ModeSymlink != 0 {
				through = true
				break
			}
		}
		if through {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.Symlink(l.target, path); err != nil && !os.IsExist(err) {
			return err
		}
	}
	return nil
}

// Attachments: files the owner adds to the goal (materials) or hands in as
// evidence. They are saved in the handoff folder, never run or opened.
const (
	maxMaterials = 5
	// MaxUpload bounds one attached file.
	MaxUpload = 8 << 20
)

var uploadExts = map[string]bool{".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".pdf": true,
	".txt": true, ".md": true, ".csv": true, ".log": true, ".json": true, ".xlsx": true, ".xls": true, ".mp4": true, ".mov": true}

var unsafeName = regexp.MustCompile(`[^\p{L}\p{N}._-]+`)

// safeName is a file name the owner chose, kept readable: letters,
// digits, ".", "_" and "-"; the extension lower case. "" when the type is
// not one AgentRelay keeps.
func safeName(name string) string {
	name = filepath.Base(strings.TrimSpace(name))
	ext := strings.ToLower(filepath.Ext(name))
	if !uploadExts[ext] {
		return ""
	}
	stem := strings.Trim(unsafeName.ReplaceAllString(strings.TrimSuffix(name, filepath.Ext(name)), "_"), "._-")
	if stem == "" {
		stem = "file"
	}
	if utf8.RuneCountInString(stem) > 60 {
		stem = string([]rune(stem)[:60])
	}
	return stem + ext
}

// UploadKinds say where an attachment goes: materials of a goal not yet a
// task (by the page's request ID) or evidence of a task.
func materialDir(request string) string { return filepath.Join("agentrelay", "materials", request) }
func evidenceDir(w *Work) string        { return filepath.Join(dirOf(w), "evidence") }

// SaveUpload keeps data as name in the handoff folder: for a task's
// evidence (task > 0) in its folder, else with the materials of request.
// It returns the path relative to the handoff folder and its SHA-256.
func SaveUpload(ctx context.Context, db *sql.DB, env Env, teamID, task int64, request, name string, data []byte) (string, string, error) {
	if !requestRE.MatchString(request) {
		return "", "", Invalid("请求无效，请刷新页面后重试。")
	}
	safe := safeName(name)
	if safe == "" {
		return "", "", Invalid("只能添加图片、PDF、表格、文本或录屏文件（例如 .png、.pdf、.xlsx、.csv、.txt、.mp4）。")
	}
	if len(data) == 0 || len(data) > MaxUpload {
		return "", "", Invalid("每个文件最多 8 MB，也不能是空文件。")
	}
	if err := env.Folder(); err != nil {
		return "", "", err
	}
	dir := materialDir(request)
	if task > 0 {
		w, err := load(ctx, db, task)
		if err != nil {
			return "", "", err
		}
		if w.TeamID != teamID {
			return "", "", Invalid("找不到这个协作任务，请刷新。")
		}
		dir = evidenceDir(w)
	}
	for i := 1; i < 100; i++ {
		file := safe
		if i > 1 {
			file = fmt.Sprintf("%s-%d%s", strings.TrimSuffix(safe, filepath.Ext(safe)), i, filepath.Ext(safe))
		}
		rel := filepath.Join(dir, file)
		if _, err := os.Lstat(filepath.Join(env.Handoff, rel)); err == nil {
			continue
		}
		sum, _, err := Publish(env.Handoff, rel, data)
		if err != nil {
			return "", "", err
		}
		return rel, sum, nil
	}
	return "", "", Invalid("同名的文件太多了，请换个名字。")
}

// checkMaterial checks an attachment of request: in its materials folder,
// a regular file with the stated content.
func checkMaterial(env Env, request string, m Material) error {
	rel, err := local(env.Handoff, m.Path)
	if err != nil || filepath.Dir(rel) != materialDir(request) {
		return Invalid("附件不在这次填写的附件里，请重新添加。")
	}
	sum, size, err := fileSum(env.Handoff, rel)
	if err != nil || sum != m.SHA || size != m.Size {
		return Invalid("附件 " + filepath.Base(rel) + " 读不到或改过了，请重新添加。")
	}
	return nil
}

// fileSum is the SHA-256 and size of a regular file inside root, not
// through a link.
func fileSum(root, rel string) (string, int64, error) {
	if err := walk(root, rel, false); err != nil {
		return "", 0, err
	}
	f, err := os.OpenFile(filepath.Join(root, rel), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > MaxUpload {
		return "", 0, ErrFile("不是普通文件。")
	}
	b, err := io.ReadAll(io.LimitReader(f, MaxUpload+1))
	if err != nil {
		return "", 0, err
	}
	return digest(b), int64(len(b)), nil
}

// materialsOf are the attachments of task id, in the order they were added.
func materialsOf(ctx context.Context, q querier, id int64) ([]Material, error) {
	rows, err := q.QueryContext(ctx, "SELECT path,sha256,size FROM team_artifact WHERE task_id=? AND kind='material' ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Material
	for rows.Next() {
		var m Material
		if err := rows.Scan(&m.Path, &m.SHA, &m.Size); err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// printable reports whether s has no control characters (a cell of the
// evidence table, a record typed by hand).
func printable(s string) bool { return strings.IndexFunc(s, unicode.IsControl) < 0 }
