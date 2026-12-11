package larksetup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Modes of the Lark setup (design「Lark 国际版」: 扫码新建, 已有应用).
const (
	ModeScan     = "scan"
	ModeExisting = "existing"
)

// state is what the provider keeps across restarts, in its state file
// (0600, replaced atomically). It holds no secret: the app secret is in
// the secret file at lark.SecretRef(AppID).
type state struct {
	V    int    `json:"v"`
	Mode string `json:"mode,omitempty"` // ModeExisting (also when empty) or ModeScan
	// AppID is the app being configured: created by the scan, or the one
	// whose credentials were pasted and accepted.
	AppID string `json:"app_id,omitempty"`
	// Scanner is the open_id RegisterApp returned for the person who
	// scanned (P27: compared with the one-time code's sender when set).
	Scanner string `json:"scanner,omitempty"`
	// Brand is RegisterApp's tenant_brand ("lark"); empty when it gave
	// none or the credentials were pasted (checked on open.larksuite.com).
	Brand string `json:"brand,omitempty"`
	// Done are the owner's confirmations of steps the platform cannot be
	// asked about (P26), by step, in Unix milliseconds.
	Done map[string]int64 `json:"done,omitempty"`
	// Review is when the owner said the version waits for an administrator.
	Review int64 `json:"review,omitempty"`
}

func (s state) mode() string {
	if s.Mode == ModeScan || s.Mode == ModeOwn {
		return s.Mode
	}
	return ModeExisting
}

func loadState(path string) (state, error) {
	st := state{V: 1}
	b, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return state{V: 1}, nil // unreadable: start over
	}
	return st, nil
}

func saveState(path string, st state) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".lark-setup-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		tmp.Close()
		return err
	}
	if _, err := tmp.Write(b); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}
