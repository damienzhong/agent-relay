package custommodel

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"agentrelay/internal/secret"
)

// FileName is the configuration file in AgentRelay's data directory. It
// never holds a key.
const FileName = "custom-models.json"

// AutoName is how Auto is shown, next to the models' names.
const AutoName = "按任务自动选"

// Auto is the line and member choice 「按任务自动选」: the tier's model is
// picked each round. It is stored where a model ID would be.
const Auto = "auto"

// Settings are the whole configuration.
type Settings struct {
	Models []Model `json:"models"`
	// Default is the model of lines and members that name none; Helper
	// the 辅助任务模型 ("" follows Default).
	Default string `json:"default,omitempty"`
	Helper  string `json:"helper,omitempty"`
	// Fast, Balanced and Max are the models of the three tiers of
	// 按任务自动选 (快速、均衡、极致).
	Fast     string `json:"fast,omitempty"`
	Balanced string `json:"balanced,omitempty"`
	Max      string `json:"max,omitempty"`
	// NoEconomy turns 经济模式 off (default on): early tool results are
	// then sent whole.
	NoEconomy bool `json:"no_economy,omitempty"`
}

// Model returns the model with the internal ID.
func (s Settings) Model(id string) (Model, bool) {
	for _, m := range s.Models {
		if m.ID == id {
			return m, true
		}
	}
	return Model{}, false
}

// Store keeps Settings in the data directory and the keys in secrets.
type Store struct {
	path    string
	secrets secret.Store
	mu      sync.Mutex
	// keys caches Keys (nil: not read yet); every change of the models or
	// keys drops it.
	keysMu sync.Mutex
	keys   []string
}

func (s *Store) dropKeys() {
	s.keysMu.Lock()
	s.keys = nil
	s.keysMu.Unlock()
}

// ErrNotFound: no model has the ID (deleted meanwhile).
var ErrNotFound = errors.New("custommodel: no such model")

// NewStore keeps the configuration in dataDir and the keys in secrets.
func NewStore(dataDir string, secrets secret.Store) *Store {
	return &Store{path: filepath.Join(dataDir, FileName), secrets: secrets}
}

// Load reads the configuration; a missing file is an empty one.
func (s *Store) Load() (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.load()
}

func (s *Store) load() (Settings, error) {
	var st Settings
	b, err := os.ReadFile(s.path)
	if errors.Is(err, os.ErrNotExist) {
		return st, nil
	}
	if err != nil {
		return st, err
	}
	if err := json.Unmarshal(b, &st); err != nil {
		return st, fmt.Errorf("custommodel: %s: %w", FileName, err)
	}
	return st, nil
}

func (s *Store) save(st Settings) error {
	b, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(s.path), 0o700); err != nil {
		return err
	}
	tmp := s.path + ".tmp"
	if err := os.WriteFile(tmp, append(b, '\n'), 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, s.path)
}

// update loads, applies f and saves when f returns nil. The cached keys
// are dropped after mu is released: Keys holds keysMu while it loads, so
// taking keysMu under mu would deadlock with it.
func (s *Store) update(f func(*Settings) error) (Settings, error) {
	s.mu.Lock()
	st, err := s.load()
	changed := false
	if err == nil {
		if err = f(&st); err == nil {
			changed = true
			err = s.save(st)
		}
	}
	s.mu.Unlock()
	if changed {
		s.dropKeys()
	}
	return st, err
}

// Name is the name the model with the internal ID is shown by, "" when
// there is none. Every place that shows the AI assistant of a line, a
// member or a task calls it at the time it shows it, so a rename shows
// at once.
func (s *Store) Name(id string) string {
	if id == Auto {
		return AutoName
	}
	st, err := s.Load()
	if err != nil {
		return ""
	}
	m, ok := st.Model(id)
	if !ok {
		return ""
	}
	return m.Name
}

func newID() string {
	b := make([]byte, 6)
	_, _ = rand.Read(b)
	return "cm-" + hex.EncodeToString(b)
}

// Add adds a model under a new internal ID and returns it. The name is
// cleaned and checked (CleanName, CheckName); an empty one gets
// SuggestName. The first model becomes the default and every tier's.
func (s *Store) Add(m Model) (Model, error) {
	_, err := s.update(func(st *Settings) error {
		m.Name = CleanName(m.Name)
		if m.Name == "" {
			m.Name = SuggestName(m.Provider, m.Model, st.Models)
		}
		if err := CheckName(m.Name, st.Models, ""); err != nil {
			return err
		}
		if strings.TrimSpace(m.Model) == "" {
			return errors.New("custommodel: no model ID")
		}
		m.ID = newID()
		if m.Effort == "" {
			m.Effort = DefaultEffort(m.Caps)
		}
		st.Models = append(st.Models, m)
		for _, p := range []*string{&st.Default, &st.Fast, &st.Balanced, &st.Max} {
			if *p == "" {
				*p = m.ID
			}
		}
		return nil
	})
	return m, err
}

// Rename gives the model a new name; bindings keep its internal ID.
func (s *Store) Rename(id, name string) (Model, error) {
	var out Model
	_, err := s.update(func(st *Settings) error {
		name = CleanName(name)
		if err := CheckName(name, st.Models, id); err != nil {
			return err
		}
		for i := range st.Models {
			if st.Models[i].ID == id {
				st.Models[i].Name = name
				out = st.Models[i]
				return nil
			}
		}
		return ErrNotFound
	})
	return out, err
}

// Edit replaces the model's settings other than its ID and name.
func (s *Store) Edit(m Model) error {
	_, err := s.update(func(st *Settings) error {
		for i := range st.Models {
			if st.Models[i].ID == m.ID {
				m.Name = st.Models[i].Name
				st.Models[i] = m
				return nil
			}
		}
		return ErrNotFound
	})
	return err
}

// Delete removes the model and returns the one that takes its place as
// the default, the helper and in the tiers (design: 删了以后改用哪个): the
// default model, or the first model left when the default is the one
// deleted; "" when none is left. The key stays while another model of the
// provider uses it.
func (s *Store) Delete(id string) (string, error) {
	var next string
	var gone Model
	st, err := s.update(func(st *Settings) error {
		kept := st.Models[:0:0]
		for _, m := range st.Models {
			if m.ID == id {
				gone = m
				continue
			}
			kept = append(kept, m)
		}
		if gone.ID == "" {
			return ErrNotFound
		}
		st.Models = kept
		next = st.Default
		if next == id {
			next = ""
			if len(kept) > 0 {
				next = kept[0].ID
			}
		}
		for _, p := range []*string{&st.Default, &st.Helper, &st.Fast, &st.Balanced, &st.Max} {
			if *p == id {
				*p = next
			}
		}
		if st.Helper == st.Default {
			st.Helper = ""
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if acct := gone.KeyAccount(); acct != "" && s.secrets != nil {
		shared := false
		for _, m := range st.Models {
			shared = shared || m.KeyAccount() == acct
		}
		if !shared {
			_ = s.secrets.Delete(KeyService, acct)
			s.dropKeys()
		}
	}
	return next, nil
}

// SetTiers saves the default, helper and tier models. Every non-empty ID
// must be a model's.
func (s *Store) SetTiers(def, helper, fast, balanced, max string) error {
	_, err := s.update(func(st *Settings) error {
		for _, id := range []string{def, helper, fast, balanced, max} {
			if _, ok := st.Model(id); id != "" && !ok {
				return ErrNotFound
			}
		}
		st.Default, st.Helper, st.Fast, st.Balanced, st.Max = def, helper, fast, balanced, max
		return nil
	})
	return err
}

// SetKey keeps the model's key (cleaned) in the secret store.
func (s *Store) SetKey(m Model, key string) error {
	key = CleanKey(key)
	acct := m.KeyAccount()
	if key == "" || acct == "" {
		return errors.New("custommodel: no key or address")
	}
	defer s.dropKeys()
	return s.secrets.Set(KeyService, acct, key)
}

// Key returns the model's key, "" when it has none. Local models never
// have one.
func (s *Store) Key(m Model) string {
	if m.Provider == Local || m.KeyAccount() == "" || s.secrets == nil {
		return ""
	}
	k, err := s.secrets.Get(KeyService, m.KeyAccount())
	if err != nil {
		return ""
	}
	return k
}

// Complete reports whether the model can be used: it has an address and,
// when remote, a key. Incomplete models are greyed out in every picker.
func (s *Store) Complete(m Model) bool {
	if m.BaseURL == "" || m.Model == "" {
		return false
	}
	return !m.NeedsKey() || s.Key(m) != ""
}

// Keys returns every stored key, for screening outgoing text. It is read
// once and kept in memory until a model or key changes, so it is cheap to
// call often.
func (s *Store) Keys() []string {
	s.keysMu.Lock()
	defer s.keysMu.Unlock()
	if s.keys != nil {
		return s.keys
	}
	st, err := s.Load()
	if err != nil {
		return nil
	}
	seen := map[string]bool{}
	out := []string{}
	for _, m := range st.Models {
		if k := s.Key(m); k != "" && !seen[k] {
			seen[k] = true
			out = append(out, k)
		}
	}
	s.keys = out
	return out
}

// AutoComplete reports whether 按任务自动选 can be used: every tier's
// model is complete.
func (s *Store) AutoComplete() bool {
	st, err := s.Load()
	if err != nil || len(st.Models) == 0 {
		return false
	}
	for _, id := range []string{st.Fast, st.Balanced, st.Max} {
		m, ok := st.Model(id)
		if !ok || !s.Complete(m) {
			return false
		}
	}
	return true
}

// SetEconomy turns 经济模式 on or off.
func (s *Store) SetEconomy(on bool) error {
	_, err := s.update(func(st *Settings) error {
		st.NoEconomy = !on
		return nil
	})
	return err
}
