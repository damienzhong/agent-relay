package app

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"agentrelay/internal/secret"
)

// EnvDataDir overrides the application data directory (tests and
// development); the --data-dir flag overrides both.
const EnvDataDir = "AGENTRELAY_DATA_DIR"

// DefaultDataDir is ~/Library/Application Support/AgentRelay.
func DefaultDataDir() (string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("app: home directory: %w", err)
	}
	return filepath.Join(home, "Library", "Application Support", "AgentRelay"), nil
}

// DataDir picks the application data directory: flag when not empty, then
// AGENTRELAY_DATA_DIR, then DefaultDataDir. The result is absolute.
func DataDir(flag string, getenv func(string) string) (string, error) {
	dir := flag
	if dir == "" {
		dir = getenv(EnvDataDir)
	}
	if dir == "" {
		return DefaultDataDir()
	}
	abs, err := filepath.Abs(dir)
	if err != nil {
		return "", fmt.Errorf("app: data directory: %w", err)
	}
	return abs, nil
}

// Paths inside the application data directory.
func ControlSocket(dataDir string) string { return filepath.Join(dataDir, "control.sock") }
func GuardSocket(dataDir string) string   { return filepath.Join(dataDir, "guard.sock") }
func DatabasePath(dataDir string) string  { return filepath.Join(dataDir, "agentrelay.db") }
func LockPath(dataDir string) string      { return filepath.Join(dataDir, "agentrelay.lock") }
func LogPath(dataDir string) string       { return filepath.Join(dataDir, "logs", "serve.log") }

// prepare creates dataDir, or tightens an existing one, to 0700 and
// refuses a directory owned by another user.
func prepare(dataDir string) error {
	if err := os.MkdirAll(dataDir, 0o700); err != nil {
		return fmt.Errorf("app: data directory: %w", err)
	}
	fi, err := os.Stat(dataDir)
	if err != nil {
		return fmt.Errorf("app: data directory: %w", err)
	}
	if !fi.IsDir() {
		return fmt.Errorf("app: %s is not a directory", dataDir)
	}
	if uid := owner(fi); uid != os.Getuid() {
		return fmt.Errorf("app: %s belongs to uid %d", dataDir, uid)
	}
	if fi.Mode().Perm() != 0o700 {
		if err := os.Chmod(dataDir, 0o700); err != nil {
			return fmt.Errorf("app: data directory permissions: %w", err)
		}
	}
	// The secret file is written 0600; an older or copied one is tightened.
	if err := os.Chmod(filepath.Join(dataDir, secret.FileName), 0o600); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("app: secret file permissions: %w", err)
	}
	return nil
}

func owner(fi os.FileInfo) int {
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return int(st.Uid)
	}
	return -1
}

// AppBundle returns the .app that contains exe
// (<bundle>.app/Contents/MacOS/agentrelay), and false for a development
// build outside a bundle.
func AppBundle(exe string) (string, bool) {
	macOS := filepath.Dir(exe)
	contents := filepath.Dir(macOS)
	bundle := filepath.Dir(contents)
	if filepath.Base(macOS) != "MacOS" || filepath.Base(contents) != "Contents" || !strings.HasSuffix(bundle, ".app") {
		return "", false
	}
	return bundle, true
}

// CheckFiles reports what is wrong with the permissions of the data
// directory and the two sockets: the directory must be the current user's
// with 0700, a socket that exists must be the user's with 0600. A missing
// socket is not reported (the background may be stopped).
func CheckFiles(dataDir string) []string {
	var problems []string
	fi, err := os.Stat(dataDir)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return []string{fmt.Sprintf("数据目录 %s 不存在", dataDir)}
	case err != nil:
		return []string{fmt.Sprintf("读不到数据目录：%v", err)}
	case owner(fi) != os.Getuid():
		problems = append(problems, fmt.Sprintf("数据目录属于另一个用户（uid %d）", owner(fi)))
	case fi.Mode().Perm() != 0o700:
		problems = append(problems, fmt.Sprintf("数据目录权限为 %04o，应为 0700", fi.Mode().Perm()))
	}
	for _, sock := range []string{ControlSocket(dataDir), GuardSocket(dataDir)} {
		fi, err := os.Lstat(sock)
		switch {
		case errors.Is(err, os.ErrNotExist):
		case err != nil:
			problems = append(problems, fmt.Sprintf("读不到 %s：%v", filepath.Base(sock), err))
		case fi.Mode()&os.ModeSocket == 0:
			problems = append(problems, fmt.Sprintf("%s 不是 socket", filepath.Base(sock)))
		case owner(fi) != os.Getuid():
			problems = append(problems, fmt.Sprintf("%s 属于另一个用户（uid %d）", filepath.Base(sock), owner(fi)))
		case fi.Mode().Perm() != 0o600:
			problems = append(problems, fmt.Sprintf("%s 权限为 %04o，应为 0600", filepath.Base(sock), fi.Mode().Perm()))
		}
	}
	fi, err = os.Lstat(filepath.Join(dataDir, secret.FileName))
	switch {
	case errors.Is(err, os.ErrNotExist):
	case err != nil:
		problems = append(problems, fmt.Sprintf("读不到密钥文件 %s：%v", secret.FileName, err))
	case !fi.Mode().IsRegular():
		problems = append(problems, fmt.Sprintf("密钥文件 %s 不是普通文件", secret.FileName))
	case owner(fi) != os.Getuid():
		problems = append(problems, fmt.Sprintf("密钥文件 %s 属于另一个用户（uid %d）", secret.FileName, owner(fi)))
	case fi.Mode().Perm() != 0o600:
		problems = append(problems, fmt.Sprintf("密钥文件 %s 权限为 %04o，应为 0600", secret.FileName, fi.Mode().Perm()))
	}
	return problems
}
