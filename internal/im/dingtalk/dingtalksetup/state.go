package dingtalksetup

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

// Permission answers of the first step.
const (
	permYes = "yes" // the owner sees 「创建应用」 in the developer console
	permNo  = "no"  // no, or not sure: the note for the administrator is shown
)

// state is what the provider keeps across restarts, in its state file
// (0600, replaced atomically). It holds no secret: the Client Secret is in
// the secret file at dingtalk.SecretRef(AppID).
type state struct {
	V int `json:"v"`
	// Perm is the answer to 「你能在钉钉里创建应用吗？」: permYes, permNo or
	// empty. The progress stays while the owner waits for the
	// administrator.
	Perm string `json:"perm,omitempty"`
	// AppID is the Client ID whose credentials were accepted.
	AppID string `json:"client_id,omitempty"`
	// Done are the owner's confirmations of steps the platform cannot be
	// asked about (P29), by step, in Unix milliseconds.
	Done map[string]int64 `json:"done,omitempty"`
	// Review is when the owner said a step waits for an administrator
	// (the permission's approval, the version's review).
	Review map[string]int64 `json:"review,omitempty"`
	// CardTemplate is the AgentRelay card template's ID pasted in 「卡片按
	// 钮」; the binding gets it. Empty with Done[doneCard] set: 「先不用按
	// 钮」, StandardCards.
	CardTemplate string `json:"card_template,omitempty"`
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
	tmp, err := os.CreateTemp(filepath.Dir(path), ".dingtalk-setup-*")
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
