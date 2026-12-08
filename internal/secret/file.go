package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// FileName is the secret file in the application data directory.
const FileName = "secrets.json"

// File keeps the apps' secrets in <data dir>/secrets.json (design「密钥文件
// 和重新配置应用」): one JSON object {"<service>/<account>": "<secret>"},
// mode 0600 in the 0700 data directory, replaced atomically (a 0600
// temporary file in the same directory, then a rename). The background,
// the setup page and the CLI use it. Safe for concurrent use within a
// process; every call reads the file, so a value another process wrote is
// seen at once.
type File struct {
	path string
	mu   sync.Mutex
}

// NewFile returns the secret file of the data directory dataDir.
func NewFile(dataDir string) *File { return &File{path: filepath.Join(dataDir, FileName)} }

// Get returns the secret of service and account; ErrNotFound when there
// is none.
func (f *File) Get(service, account string) (string, error) {
	k, err := fileKey(service, account)
	if err != nil {
		return "", err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	if err != nil {
		return "", err
	}
	v, ok := m[k]
	if !ok || v == "" {
		return "", ErrNotFound
	}
	return v, nil
}

// Set creates or replaces the secret of service and account. The value
// must be one non-empty line.
func (f *File) Set(service, account, value string) error {
	k, err := fileKey(service, account)
	if err != nil {
		return err
	}
	if value == "" || strings.ContainsAny(value, "\r\n") {
		return errors.New("secret: value must be one non-empty line")
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	if err != nil {
		return err
	}
	m[k] = value
	return f.write(m)
}

// Delete removes the secret if it exists.
func (f *File) Delete(service, account string) error {
	k, err := fileKey(service, account)
	if err != nil {
		return err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	m, err := f.read()
	if err != nil {
		return err
	}
	if _, ok := m[k]; !ok {
		return nil
	}
	delete(m, k)
	return f.write(m)
}

func fileKey(service, account string) (string, error) {
	if service == "" || account == "" || strings.Contains(service, "/") {
		return "", errors.New("secret: service and account must not be empty, service without '/'")
	}
	return service + "/" + account, nil
}

// read returns the file's entries; a missing file has none. A damaged file
// is an error, so Set does not write over secrets it could not read.
func (f *File) read() (map[string]string, error) {
	b, err := os.ReadFile(f.path)
	if errors.Is(err, fs.ErrNotExist) {
		return map[string]string{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("secret: read %s: %w", FileName, err)
	}
	m := map[string]string{}
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("secret: %s is damaged", FileName)
	}
	return m, nil
}

// write replaces the file with m: a 0600 temporary file in the same
// directory, synced, then renamed over it.
func (f *File) write(m map[string]string) error {
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	dir := filepath.Dir(f.path)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("secret: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".secrets-*.tmp")
	if err != nil {
		return fmt.Errorf("secret: %w", err)
	}
	defer os.Remove(tmp.Name())
	err = tmp.Chmod(0o600)
	if err == nil {
		_, err = tmp.Write(b)
	}
	if err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), f.path)
	}
	if err != nil {
		return fmt.Errorf("secret: write %s: %w", FileName, err)
	}
	return nil
}
