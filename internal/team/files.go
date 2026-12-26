package team

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
	"unicode"
)

// MaxInput bounds a handoff note or a report read from the handoff folder.
const MaxInput = 512 << 10

// Places a handoff folder must keep out of. Paths are real paths.
type Places struct {
	Home, Project, Data string
}

// systemRoots are macOS system folders; a handoff folder must not be one of
// them or inside one. /private/tmp itself is refused, its subfolders not.
var (
	systemExact = []string{"/", "/users", "/private", "/private/var", "/private/tmp", "/var", "/tmp", "/volumes"}
	systemTrees = []string{"/etc", "/private/etc", "/usr", "/system", "/library", "/bin", "/sbin", "/dev", "/applications",
		"/private/var/db", "/private/var/root", "/private/var/log", "/cores", "/opt"}
	// homeTrees hold credentials, keychains, app data or AI session stores.
	homeTrees = []string{".ssh", "Library", ".gnupg", ".aws", ".kube", ".docker", ".kiro", ".codex", ".claude", ".config", ".netrc"}
)

// under reports whether path is root or below it, by whole components.
func under(root, path string) bool {
	if root == "" || path == "" {
		return false
	}
	rel, err := filepath.Rel(root, path)
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

func foldUnder(root, path string) bool { return under(strings.ToLower(root), strings.ToLower(path)) }

// HandoffProblem checks a handoff folder, already a real path, against the
// places it must stay out of. It is used when the folder is configured and
// again before every read or write, so a folder swapped for a link later
// is refused too. "" means usable.
func HandoffProblem(dir string, p Places) string {
	if dir == "" {
		return "还没有设置交接目录。"
	}
	if !filepath.IsAbs(dir) || filepath.Clean(dir) != dir {
		return "交接目录需要完整路径。"
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return "找不到交接目录。"
	}
	if real != dir {
		return "交接目录被换成了链接，请重新选择。"
	}
	if fi, err := os.Lstat(dir); err != nil || !fi.IsDir() {
		return "交接目录不是文件夹。"
	}
	low := strings.ToLower(dir)
	for _, s := range systemExact {
		if low == s {
			return "交接目录不能使用系统目录。"
		}
	}
	for _, s := range systemTrees {
		if foldUnder(s, low) {
			return "交接目录不能使用系统目录。"
		}
	}
	if p.Home != "" {
		if foldUnder(dir, p.Home) {
			return "交接目录不能是个人主目录或包含它的目录。"
		}
		for _, t := range homeTrees {
			if foldUnder(filepath.Join(p.Home, t), dir) {
				return "交接目录不能放在 ~/" + t + " 这类存放密钥或应用数据的位置。"
			}
		}
	}
	if p.Project != "" && (foldUnder(p.Project, dir) || foldUnder(dir, p.Project)) {
		return "交接目录要放在项目之外，不能是项目目录、它的子目录或包含项目的上级目录。"
	}
	if p.Data != "" && (foldUnder(p.Data, dir) || foldUnder(dir, p.Data)) {
		return "交接目录不能使用 AgentRelay 自己的数据目录。"
	}
	return ""
}

// SessionFolders are the folders a Kiro session bound to a member of
// project may have been opened on: the project itself, then each folder
// that contains it, nearest first. Excluded: the root, system folders,
// the home directory and the folders containing it, the places in the
// home that hold credentials or app data, and AgentRelay's data
// directory. project and the places are real paths.
func SessionFolders(project string, p Places) []string {
	if !filepath.IsAbs(project) || filepath.Clean(project) != project {
		return nil
	}
	out := []string{project}
	for child, d := project, filepath.Dir(project); d != child && d != "/"; child, d = d, filepath.Dir(d) {
		if SessionFolderProblem(d, p) == "" {
			out = append(out, d)
		}
	}
	return out
}

// SessionFolderProblem says why dir, a folder that contains the project,
// cannot be a bound session's folder ("" when it can). Without the home
// directory none can: it is what keeps the home and the places in it out,
// and an unknown home is a failure, not "nothing to keep out".
func SessionFolderProblem(dir string, p Places) string {
	low := strings.ToLower(dir)
	if dir == "/" || dir == "" {
		return "根目录"
	}
	if p.Home == "" || !filepath.IsAbs(p.Home) {
		return "不知道个人主目录在哪里"
	}
	for _, s := range systemExact {
		if low == s {
			return "系统目录"
		}
	}
	for _, s := range systemTrees {
		if foldUnder(s, low) {
			return "系统目录"
		}
	}
	if foldUnder(dir, p.Home) {
		return "个人主目录"
	}
	for _, t := range homeTrees {
		if foldUnder(filepath.Join(p.Home, t), dir) {
			return "存放密钥或应用数据的位置"
		}
	}
	if p.Data != "" && (foldUnder(p.Data, dir) || foldUnder(dir, p.Data)) {
		return "AgentRelay 的数据目录"
	}
	return ""
}

// ErrFile is a refused file inside the handoff folder, with what to do.
type ErrFile string

func (e ErrFile) Error() string { return string(e) }

// local turns what the owner typed into a clean path relative to root. An
// absolute path must lie inside root.
func local(root, name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", ErrFile("请填写文件在交接目录里的位置。")
	}
	if strings.IndexFunc(name, func(r rune) bool { return r == 0 || unicode.IsControl(r) }) >= 0 {
		return "", ErrFile("文件位置里有不能用的字符，请重新填写。")
	}
	if filepath.IsAbs(name) {
		rel, err := filepath.Rel(root, filepath.Clean(name))
		if err != nil {
			return "", ErrFile("文件要在交接目录里。")
		}
		name = rel
	}
	name = filepath.Clean(name)
	if !filepath.IsLocal(name) || name == "." {
		return "", ErrFile("文件要在交接目录里。")
	}
	return name, nil
}

// walk checks every existing component below root, refusing links. With
// mkdir, missing folders are created (0700) and checked again.
func walk(root, rel string, mkdir bool) error {
	cur := root
	parts := strings.Split(rel, string(filepath.Separator))
	for _, part := range parts[:len(parts)-1] {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if os.IsNotExist(err) && mkdir {
			if err := os.Mkdir(cur, 0o700); err != nil && !os.IsExist(err) {
				return err
			}
			fi, err = os.Lstat(cur)
		}
		if err != nil {
			if os.IsNotExist(err) {
				return ErrFile("找不到这个文件。")
			}
			return err
		}
		if !fi.IsDir() {
			return ErrFile("路径里有链接或不是文件夹的部分，已拒绝。")
		}
	}
	return nil
}

// Digest is the SHA-256 of b as AgentRelay records files (hex).
func Digest(b []byte) string { return digest(b) }

func digest(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// ReadFile reads one regular file inside root: no links anywhere on the
// route, no hard-linked file, at most MaxInput bytes, Markdown or text
// only. The file is opened without following links and checked to be the
// one inspected. It returns the clean relative path, content and SHA-256.
func ReadFile(root, name string) (string, []byte, string, error) {
	return readFileMax(root, name, MaxInput)
}

// maxManifest is how large a copy's manifest may be (a big project lists
// tens of thousands of files).
const maxManifest = 64 << 20

// readFileMax is ReadFile with another size limit.
func readFileMax(root, name string, max int64) (string, []byte, string, error) {
	rel, err := local(root, name)
	if err != nil {
		return "", nil, "", err
	}
	switch strings.ToLower(filepath.Ext(rel)) {
	case ".md", ".markdown", ".txt":
	default:
		return "", nil, "", ErrFile("只能读取 Markdown 或文本文件（.md、.txt）。")
	}
	if err := walk(root, rel, false); err != nil {
		return "", nil, "", err
	}
	path := filepath.Join(root, rel)
	before, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return "", nil, "", ErrFile("找不到这个文件。")
	}
	if err != nil {
		return "", nil, "", err
	}
	if !before.Mode().IsRegular() {
		return "", nil, "", ErrFile("这不是普通文件（可能是链接或文件夹），已拒绝。")
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", nil, "", ErrFile("打不开这个文件。")
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil || !os.SameFile(before, fi) || !fi.Mode().IsRegular() {
		return "", nil, "", ErrFile("文件在读取时被替换了，请重试。")
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); !ok || st.Nlink != 1 {
		return "", nil, "", ErrFile("这个文件有硬链接，已拒绝。")
	}
	if fi.Size() > max {
		return "", nil, "", ErrFile("文件超过 512 KB，请精简后再试。")
	}
	b, err := io.ReadAll(io.LimitReader(f, max+1))
	if err != nil {
		return "", nil, "", err
	}
	if int64(len(b)) > max {
		return "", nil, "", ErrFile("文件超过 512 KB，请精简后再试。")
	}
	return rel, b, digest(b), nil
}

// tempPrefix names Publish's temporary files.
const tempPrefix = ".tmp-"

// staleTemp is how old an unlinked temporary file must be before sweep
// removes it: a live Publish in the same folder finishes long before.
const staleTemp = 10 * time.Minute

// sweep removes what an interrupted Publish left in dir: a temporary file
// still hard-linked to a published file (killed between the link and the
// removal, which leaves the published file with two links), or an old
// temporary file that was never linked. Only regular files named like
// Publish's are touched, never through a link.
func sweep(dir string) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	var published []os.FileInfo
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), tempPrefix) && e.Type().IsRegular() {
			if fi, err := os.Lstat(filepath.Join(dir, e.Name())); err == nil {
				published = append(published, fi)
			}
		}
	}
	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), tempPrefix) || !e.Type().IsRegular() {
			continue
		}
		path := filepath.Join(dir, e.Name())
		fi, err := os.Lstat(path)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		linked := false
		for _, p := range published {
			if os.SameFile(fi, p) {
				linked = true
				break
			}
		}
		if linked || time.Since(fi.ModTime()) > staleTemp {
			_ = os.Remove(path)
		}
	}
}

// Publish writes data at rel inside root without replacing anything: a
// temporary file in the same folder is written, synced and hard-linked to
// the name. An existing file with the same content counts as published
// (a repeated publish after a crash); a different one is refused.
func Publish(root, rel string, data []byte) (string, bool, error) {
	rel, err := local(root, rel)
	if err != nil {
		return "", false, err
	}
	if err := walk(root, rel, true); err != nil {
		return "", false, err
	}
	path := filepath.Join(root, rel)
	sweep(filepath.Dir(path))
	sum := digest(data)
	check := func() (bool, error) {
		fi, err := os.Lstat(path)
		if os.IsNotExist(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if !fi.Mode().IsRegular() {
			return false, ErrFile("任务目录里有同名的链接或文件夹，已停止写入。")
		}
		_, old, oldSum, err := ReadFile(root, rel)
		if err != nil {
			return false, err
		}
		if oldSum != sum || len(old) != len(data) {
			return false, ErrFile("任务目录里已有内容不同的同名文件，没有覆盖。")
		}
		return true, nil
	}
	if ok, err := check(); ok || err != nil {
		return sum, ok, err
	}
	var nonce [8]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", false, err
	}
	tmp := filepath.Join(filepath.Dir(path), tempPrefix+hex.EncodeToString(nonce[:]))
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW, 0o600)
	if err != nil {
		return "", false, err
	}
	defer os.Remove(tmp)
	if _, err := f.Write(data); err != nil {
		f.Close()
		return "", false, err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return "", false, err
	}
	if err := f.Close(); err != nil {
		return "", false, err
	}
	if err := os.Link(tmp, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			ok, err := check()
			return sum, ok, err
		}
		return "", false, err
	}
	return sum, false, nil
}
