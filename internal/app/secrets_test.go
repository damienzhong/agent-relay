package app

import (
	"context"
	"fmt"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/secret"
	"agentrelay/internal/store"
)

// fakeKeychain is the login keychain of the migration test: readable
// items, items another signature wrote (ErrAccessDenied), and the calls.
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
		return "", secret.ErrAccessDenied
	}
	if v, ok := k.items[ref]; ok {
		return v, nil
	}
	return "", secret.ErrNotFound
}

func (k *fakeKeychain) Delete(service, account string) error {
	k.mu.Lock()
	defer k.mu.Unlock()
	ref := service + "/" + account
	k.calls = append(k.calls, "delete "+ref)
	if k.locked[ref] {
		return secret.ErrAccessDenied
	}
	delete(k.items, ref)
	return nil
}

// TestMigrateSecrets: at the start the secrets of the bindings that are
// not removed and the pending entries move from the keychain to the
// secret file; a readable one leaves the keychain, an unreadable one is
// skipped and its line's connection reports secret_missing; no other
// keychain item is touched and the log has no value.
func TestMigrateSecrets(t *testing.T) {
	const (
		appA, secA = "cli_synthetic_moved", "synthetic-secret-moved-0001"
		appB, secB = "cli_synthetic_locked", "synthetic-secret-locked-0002"
		appC, secC = "cli_synthetic_replaced", "synthetic-secret-replaced-0003"
		appD, secD = "ding_synthetic_draft", "synthetic-secret-draft-0004"
		secP       = "synthetic-secret-pending-0005"
		secO       = "synthetic-secret-other-0006"
	)
	dir := t.TempDir()
	db, err := store.Open(filepath.Join(dir, "agentrelay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'kiro', '/synthetic/kiro-cli', '3.8.2', '/synthetic/kh', 0)`,
		fmt.Sprintf(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, tenant_id, owner_user_id, owner_chat_id, created_at) VALUES
			(1, 'lark', 'larksuite', '%[1]s', 'agentrelay.lark/%[1]s', 't', 'ou_a', 'oc_a', 0),
			(2, 'lark', 'larksuite', '%[2]s', 'agentrelay.lark/%[2]s', 't', 'ou_b', 'oc_b', 0),
			(3, 'lark', 'larksuite', '%[3]s', 'agentrelay.lark/%[3]s', 't', 'ou_c', 'oc_c', 0),
			(4, 'dingtalk', 'dingtalk', '%[4]s', 'agentrelay.dingtalk/%[4]s', 'corp', 'staff', 'cid', 0)`, appA, appB, appC, appD),
		// 1 and 2 serve, 4 is a draft; 3 was replaced (no line any more).
		`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, verify_state, line_state, updated_at) VALUES
			(1, 1, 1, 'verified', 'active', 0), (2, 1, 1, 'verified', 'active', 0), (4, 1, 0, 'unverified', 'draft', 0)`,
	} {
		if _, err := db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	kc := &fakeKeychain{
		items: map[string]string{"agentrelay.lark/" + appA: secA, "agentrelay.lark/" + appC: secC, "agentrelay.dingtalk/" + appD: secD,
			"agentrelay.lark/pending": secP, "agentrelay.other/x": secO},
		locked: map[string]bool{"agentrelay.lark/" + appB: true},
	}
	file := secret.NewFile(dir)
	var logs strings.Builder
	var lmu sync.Mutex
	logf := func(format string, args ...any) {
		lmu.Lock()
		defer lmu.Unlock()
		fmt.Fprintf(&logs, format+"\n", args...)
	}
	migrateSecrets(context.Background(), db, file, kc, logf)

	for ref, want := range map[string]string{"agentrelay.lark/" + appA: secA, "agentrelay.dingtalk/" + appD: secD, "agentrelay.lark/pending": secP} {
		s, a, _ := strings.Cut(ref, "/")
		if got, err := file.Get(s, a); err != nil || got != want {
			t.Errorf("file %s = %q, %v; want the keychain's value", ref, got, err)
		}
	}
	for _, ref := range []string{"agentrelay.lark/" + appB, "agentrelay.lark/" + appC, "agentrelay.other/x"} {
		s, a, _ := strings.Cut(ref, "/")
		if _, err := file.Get(s, a); err == nil {
			t.Errorf("file has %s", ref)
		}
	}
	wantLeft := map[string]string{"agentrelay.lark/" + appC: secC, "agentrelay.other/x": secO}
	if !reflect.DeepEqual(kc.items, wantLeft) {
		t.Errorf("keychain left with %v, want %v", kc.items, wantLeft)
	}
	sort.Strings(kc.calls)
	for _, c := range kc.calls {
		if strings.Contains(c, appC) || strings.Contains(c, "agentrelay.other") {
			t.Errorf("touched a keychain item it should not: %s", c)
		}
	}
	for _, v := range []string{secA, secB, secC, secD, secP, secO} {
		if strings.Contains(logs.String(), v) {
			t.Errorf("log has a secret value:\n%s", logs.String())
		}
	}
	if !strings.Contains(logs.String(), appB+" from the keychain: locked") {
		t.Errorf("log does not say the locked one was skipped:\n%s", logs.String())
	}

	// The lines on the real Lark channel: A connects with the moved
	// secret, B reports secret_missing (the line card's 「重新配置应用」).
	srv := larktest.New(t, appA, secA)
	ch, err := lark.New(lark.Config{DB: db, Secrets: file, BaseURL: srv.URL, Logf: logf})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go ch.Receive(ctx, func(im.Event) {})
	deadline := time.Now().Add(10 * time.Second)
	for !ch.Status(appA).Online() || ch.Status(appB).Code != lark.ConnNoSecret {
		if time.Now().After(deadline) {
			t.Fatalf("A %+v, B %+v", ch.Status(appA), ch.Status(appB))
		}
		time.Sleep(20 * time.Millisecond)
	}
	if lark.ConnNoSecret != "secret_missing" {
		t.Errorf("the missing secret's code is %q", lark.ConnNoSecret)
	}
	if st := ch.Status(appB); st.State != lark.StateFailed {
		t.Errorf("B's state %q", st.State)
	}
}
