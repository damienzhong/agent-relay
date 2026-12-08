package secret

import (
	"errors"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
)

// fakeKeychain stands in for the login keychain: items, items another
// program wrote (ErrAccessDenied), and every call it got.
type fakeKeychain struct {
	mu     sync.Mutex
	items  map[string]string
	locked map[string]bool
	calls  []string
}

func (k *fakeKeychain) Get(service, account string) (string, error) {
	k.mu.Lock()
	defer k.mu.Unlock()
	ref := service + "/" + account
	k.calls = append(k.calls, "get "+ref)
	if k.locked[ref] {
		return "", ErrAccessDenied
	}
	v, ok := k.items[ref]
	if !ok {
		return "", ErrNotFound
	}
	return v, nil
}

func (k *fakeKeychain) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	ref := service + "/" + account
	k.calls = append(k.calls, "delete "+ref)
	if k.locked[ref] {
		return ErrAccessDenied
	}
	delete(k.items, ref)
	return nil
}

func TestMigrate(t *testing.T) {
	f := NewFile(t.TempDir())
	if err := f.Set("agentrelay.lark", "cli_in_file", "synthetic-file"); err != nil {
		t.Fatal(err)
	}
	kc := &fakeKeychain{
		items: map[string]string{
			"agentrelay.lark/cli_readable":      "synthetic-readable",
			"agentrelay.lark/cli_in_file":       "synthetic-stale",
			"agentrelay.dingtalk/pending":       "synthetic-pending",
			"agentrelay.lark/cli_not_mentioned": "synthetic-other",
		},
		locked: map[string]bool{"agentrelay.dingtalk/ding_locked": true},
	}
	got := Migrate(f, kc, []string{"agentrelay.lark/cli_readable", "agentrelay.dingtalk/ding_locked", "agentrelay.lark/cli_in_file",
		"agentrelay.dingtalk/pending", "agentrelay.lark/pending", "agentrelay.lark/cli_readable", "bad"})
	want := []Moved{{"agentrelay.lark/cli_readable", "moved"}, {"agentrelay.dingtalk/ding_locked", "locked"}, {"agentrelay.dingtalk/pending", "moved"}}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("Migrate = %v, want %v", got, want)
	}
	// Readable: in the file, gone from the keychain.
	for ref, v := range map[string]string{"agentrelay.lark/cli_readable": "synthetic-readable", "agentrelay.dingtalk/pending": "synthetic-pending",
		"agentrelay.lark/cli_in_file": "synthetic-file"} {
		s, a, _ := strings.Cut(ref, "/")
		if got, err := f.Get(s, a); err != nil || got != v {
			t.Errorf("file %s = %q, %v; want %q", ref, got, err, v)
		}
	}
	if _, ok := kc.items["agentrelay.lark/cli_readable"]; ok {
		t.Error("the moved keychain item was not deleted")
	}
	// Unreadable: skipped, not in the file, left in the keychain.
	if _, err := f.Get("agentrelay.dingtalk", "ding_locked"); !errors.Is(err, ErrNotFound) {
		t.Errorf("locked item in the file: %v", err)
	}
	// The file already had it: the keychain is not touched for it. Other
	// items are never read or written.
	sort.Strings(kc.calls)
	wantCalls := []string{"delete agentrelay.dingtalk/pending", "delete agentrelay.lark/cli_readable", "get agentrelay.dingtalk/ding_locked",
		"get agentrelay.dingtalk/pending", "get agentrelay.lark/cli_readable", "get agentrelay.lark/pending"}
	if !reflect.DeepEqual(kc.calls, wantCalls) {
		t.Errorf("keychain calls %v, want %v", kc.calls, wantCalls)
	}
	if kc.items["agentrelay.lark/cli_in_file"] != "synthetic-stale" || kc.items["agentrelay.lark/cli_not_mentioned"] != "synthetic-other" {
		t.Errorf("other keychain items changed: %v", kc.items)
	}
	// A second start finds everything in the file.
	kc.calls = nil
	if got := Migrate(f, kc, []string{"agentrelay.lark/cli_readable", "agentrelay.dingtalk/ding_locked"}); !reflect.DeepEqual(got, []Moved{{"agentrelay.dingtalk/ding_locked", "locked"}}) {
		t.Errorf("second Migrate = %v", got)
	}
	if !reflect.DeepEqual(kc.calls, []string{"get agentrelay.dingtalk/ding_locked"}) {
		t.Errorf("second run's keychain calls %v", kc.calls)
	}
}
