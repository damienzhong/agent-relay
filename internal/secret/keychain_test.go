package secret

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"testing"
)

func TestRoundTrip(t *testing.T) {
	// This test writes the login keychain and can wait on a system dialog,
	// so it only runs when asked for explicitly.
	if os.Getenv("AGENTRELAY_KEYCHAIN_TEST") != "1" {
		t.Skip("set AGENTRELAY_KEYCHAIN_TEST=1 to run against the login keychain")
	}
	b := make([]byte, 6)
	rand.Read(b)
	service := "agentrelay-test-" + hex.EncodeToString(b)
	t.Cleanup(func() { Delete(service, "acct") })

	if _, err := Get(service, "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get before Set = %v", err)
	}
	for _, v := range []string{`va lue "quoted" \slash`, "second"} {
		if err := Set(service, "acct", v); err != nil {
			t.Fatal(err)
		}
		got, err := Get(service, "acct")
		if err != nil || got != v {
			t.Fatalf("Get = %q, %v; want %q", got, err, v)
		}
	}
	if err := Set(service, "acct", "two\nlines"); err == nil {
		t.Error("multi-line value accepted")
	}
	if err := Delete(service, "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := Get(service, "acct"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete = %v", err)
	}
}
