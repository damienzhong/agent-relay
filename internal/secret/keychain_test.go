package secret

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// helperEnv makes the test binary (or a re-signed copy of it) run one
// keychain operation and print the outcome, standing in for another
// program.
const helperEnv = "AGENTRELAY_SECRET_HELPER"

func TestMain(m *testing.M) {
	if os.Getenv(helperEnv) == "1" {
		os.Exit(helperMain())
	}
	os.Exit(m.Run())
}

type helperResult struct {
	Value string `json:"value"`
	Err   string `json:"err"` // "", "not_found", "access_denied" or a message
}

func errCode(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, ErrNotFound):
		return "not_found"
	case errors.Is(err, ErrAccessDenied):
		return "access_denied"
	default:
		return err.Error()
	}
}

func helperMain() int {
	var res helperResult
	kc, err := openKeychain(os.Getenv("KC_PATH"))
	if err == nil {
		svc, acct := os.Getenv("KC_SERVICE"), os.Getenv("KC_ACCOUNT")
		switch op := os.Getenv("KC_OP"); op {
		case "get":
			res.Value, err = kc.get(svc, acct)
		case "set":
			err = kc.set(svc, acct, os.Getenv("KC_VALUE"))
		case "delete":
			err = kc.delete(svc, acct)
		default:
			err = errors.New("unknown op " + op)
		}
	}
	res.Err = errCode(err)
	json.NewEncoder(os.Stdout).Encode(res)
	return 0
}

// openKeychain opens a keychain file by path (SecKeychainOpen).
func openKeychain(path string) (keychain, error) {
	if err := Init(); err != nil {
		return keychain{}, err
	}
	var ref uintptr
	if st := lib.keychainOpen(path, &ref); st != errSecSuccess || ref == 0 {
		return keychain{}, &StatusError{Op: "open keychain", Status: st}
	}
	return keychain{ref: ref}, nil
}

// tempKeychain creates an empty keychain file in t.TempDir(). Creating a
// keychain adds only login and System keychains to the search list
// (shouldAddToSearchList in Security's StorageManager.cpp, rdar://13529331),
// so the login keychain, the default keychain and the user's search list
// stay as they are; TestTempKeychainLeavesUserKeychainsAlone checks it.
func tempKeychain(t *testing.T) (keychain, string) {
	t.Helper()
	if err := Init(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "agentrelay-test.keychain")
	pw := []byte(randomHex(t))
	var ref uintptr
	if st := lib.keychainCreate(path, uint32(len(pw)), pw, false, 0, &ref); st != errSecSuccess || ref == 0 {
		t.Fatalf("SecKeychainCreate = %d", st)
	}
	t.Cleanup(func() { lib.release(ref) })
	return keychain{ref: ref}, path
}

func randomHex(t *testing.T) string {
	t.Helper()
	b := make([]byte, 8)
	if _, err := rand.Read(b); err != nil {
		t.Fatal(err)
	}
	return hex.EncodeToString(b)
}

func service(t *testing.T) string { return "agentrelay-test-" + randomHex(t) }

// runHelper runs op in bin against the keychain file at path. The deadline
// turns a keychain dialog, which must never appear, into a failure.
func runHelper(t *testing.T, bin, path, op, svc, acct, value string) helperResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "-test.run=^$")
	cmd.Env = []string{helperEnv + "=1", "HOME=" + os.Getenv("HOME"), "PATH=/usr/bin:/bin",
		"KC_PATH=" + path, "KC_OP=" + op, "KC_SERVICE=" + svc, "KC_ACCOUNT=" + acct, "KC_VALUE=" + value}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("%s %s: %v, stderr %q", filepath.Base(bin), op, err, stderr.String())
	}
	var res helperResult
	if err := json.Unmarshal(out, &res); err != nil {
		t.Fatalf("%s %s: output %q: %v", filepath.Base(bin), op, out, err)
	}
	return res
}

// otherBinary copies the test binary and signs the copy ad hoc under
// another identifier: the same code with another cdhash, which is what a
// rebuilt development build has. (P20 built two programs that differ in
// one -X variable; a re-signed copy needs no go build inside the test.)
func otherBinary(t *testing.T) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "secret-other.test")
	in, err := os.Open(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(out, in); err != nil {
		t.Fatal(err)
	}
	if err := out.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := exec.Command("/usr/bin/codesign", "--force", "--sign", "-", "--identifier", "agentrelay.secret.other", dst).CombinedOutput(); err != nil {
		t.Fatalf("codesign: %v: %s", err, b)
	}
	if a, b := cdhash(t, exe), cdhash(t, dst); a == b {
		t.Fatalf("re-signed copy has the same cdhash %s", a)
	}
	return dst
}

func cdhash(t *testing.T, path string) string {
	t.Helper()
	out, err := exec.Command("/usr/bin/codesign", "-dvvv", path).CombinedOutput()
	if err != nil {
		t.Fatalf("codesign -dvvv %s: %v: %s", path, err, out)
	}
	for _, line := range strings.Split(string(out), "\n") {
		if h, ok := strings.CutPrefix(line, "CDHash="); ok {
			return h
		}
	}
	t.Fatalf("no CDHash in %s", out)
	return ""
}

func TestRoundTrip(t *testing.T) {
	kc, _ := tempKeychain(t)
	svc := service(t)
	if _, err := kc.get(svc, "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get before set = %v; want ErrNotFound", err)
	}
	for _, v := range []string{`va lue "quoted" \slash 密钥`, "second"} {
		if err := kc.set(svc, "acct", v); err != nil {
			t.Fatal(err)
		}
		if got, err := kc.get(svc, "acct"); err != nil || got != v {
			t.Fatalf("get = %q, %v; want %q", got, err, v)
		}
	}
	for _, bad := range []string{"two\nlines", "carriage\rreturn", "trailing\n", ""} {
		if err := kc.set(svc, "acct", bad); err == nil {
			t.Errorf("value %q accepted", bad)
		}
	}
	if got, err := kc.get(svc, "acct"); err != nil || got != "second" {
		t.Fatalf("a rejected value changed the item: %q, %v", got, err)
	}
	if err := kc.set("", "acct", "v"); err == nil {
		t.Error("empty service accepted")
	}
	if err := kc.delete(svc, "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.get(svc, "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("get after delete = %v; want ErrNotFound", err)
	}
	if err := kc.delete(svc, "acct"); err != nil {
		t.Fatalf("second delete = %v; want nil", err)
	}
}

// Queries, updates and deletes only look in the keychain they name: the
// search list is honoured, so nothing falls through to the login keychain.
func TestKeychainsAreSeparate(t *testing.T) {
	a, _ := tempKeychain(t)
	b, _ := tempKeychain(t)
	svc := service(t)
	if err := a.set(svc, "acct", "in-a"); err != nil {
		t.Fatal(err)
	}
	if _, err := b.get(svc, "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("b.get = %v; want ErrNotFound", err)
	}
	if err := b.set(svc, "acct", "in-b"); err != nil {
		t.Fatal(err)
	}
	if err := b.delete(svc, "acct"); err != nil {
		t.Fatal(err)
	}
	if got, err := a.get(svc, "acct"); err != nil || got != "in-a" {
		t.Fatalf("a.get after b's set and delete = %q, %v; want in-a", got, err)
	}
}

// Another executable reading, without user interaction, gets
// ErrAccessDenied (-25293) and no dialog; the same executable in another
// process reads the item.
func TestOtherBinaryIsDenied(t *testing.T) {
	kc, path := tempKeychain(t)
	svc := service(t)
	if err := kc.set(svc, "a", "value-a"); err != nil {
		t.Fatal(err)
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if r := runHelper(t, exe, path, "get", svc, "a", ""); r.Err != "" || r.Value != "value-a" {
		t.Fatalf("same binary in another process: %+v; want value-a", r)
	}
	other := otherBinary(t)
	if r := runHelper(t, other, path, "get", svc, "a", ""); r.Err != "access_denied" || r.Value != "" {
		t.Fatalf("other binary: %+v; want access_denied", r)
	}
	// The other binary's own item works for it and is denied to this one.
	if r := runHelper(t, other, path, "set", svc, "b", "value-b"); r.Err != "" {
		t.Fatalf("other binary set: %+v", r)
	}
	if r := runHelper(t, other, path, "get", svc, "b", ""); r.Err != "" || r.Value != "value-b" {
		t.Fatalf("other binary reads its own item: %+v", r)
	}
	if got, err := kc.get(svc, "b"); !errors.Is(err, ErrAccessDenied) || got != "" {
		t.Fatalf("get of the other binary's item = %q, %v; want ErrAccessDenied", got, err)
	}
	// Without the check in set, SecItemUpdate lets the other binary replace
	// the data of an item it cannot read, and the item still trusts only
	// its creator. Deleting it fails with errSecInvalidOwnerEdit.
	if r := runHelper(t, other, path, "set", svc, "a", "from-other"); r.Err != "access_denied" {
		t.Fatalf("other binary overwrote the item: %+v; want access_denied", r)
	}
	if r := runHelper(t, other, path, "delete", svc, "a", ""); r.Err != "access_denied" {
		t.Fatalf("other binary delete: %+v; want access_denied", r)
	}
	if got, err := kc.get(svc, "a"); err != nil || got != "value-a" {
		t.Fatalf("item after the other binary's set and delete = %q, %v; want value-a", got, err)
	}
	if err := kc.set(svc, "a", "value-a2"); err != nil {
		t.Fatalf("the creator replaces its own item: %v", err)
	}
	if got, err := kc.get(svc, "a"); err != nil || got != "value-a2" {
		t.Fatalf("get after replace = %q, %v", got, err)
	}
}

// The test keychains never touch the user's keychains: the search list and
// the default keychain are the same before and after.
func TestTempKeychainLeavesUserKeychainsAlone(t *testing.T) {
	before := userKeychains(t)
	kc, path := tempKeychain(t)
	if err := kc.set(service(t), "acct", "v"); err != nil {
		t.Fatal(err)
	}
	after := userKeychains(t)
	if before != after {
		t.Fatalf("user keychains changed:\n%s\n---\n%s", before, after)
	}
	if strings.Contains(after, filepath.Base(path)) {
		t.Fatalf("test keychain %s in the user's search list:\n%s", path, after)
	}
}

// userKeychains lists the user's search list and default keychain. Only
// names are listed; no item is read.
func userKeychains(t *testing.T) string {
	t.Helper()
	var all []string
	for _, args := range [][]string{{"list-keychains", "-d", "user"}, {"default-keychain", "-d", "user"}} {
		out, err := exec.Command("/usr/bin/security", args...).CombinedOutput()
		if err != nil {
			t.Fatalf("security %v: %v: %s", args, err, out)
		}
		all = append(all, string(out))
	}
	return strings.Join(all, "")
}

// TestLoginKeychain runs the login keychain (Keychain, the default
// keychain's set) against the real login keychain. It only runs when asked
// for explicitly.
func TestLoginKeychain(t *testing.T) {
	if os.Getenv("AGENTRELAY_KEYCHAIN_TEST") != "1" {
		t.Skip("set AGENTRELAY_KEYCHAIN_TEST=1 to run against the login keychain")
	}
	svc := service(t)
	kc := Keychain{}
	t.Cleanup(func() { kc.Delete(svc, "acct") })
	if _, err := kc.Get(svc, "acct"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get before Set = %v", err)
	}
	for _, v := range []string{`va lue "quoted" \slash`, "second"} {
		if err := defaultKeychain.set(svc, "acct", v); err != nil {
			t.Fatal(err)
		}
		if got, err := kc.Get(svc, "acct"); err != nil || got != v {
			t.Fatalf("Get = %q, %v; want %q", got, err, v)
		}
	}
	if err := defaultKeychain.set(svc, "acct", "two\nlines"); err == nil {
		t.Error("multi-line value accepted")
	}
	if err := kc.Delete(svc, "acct"); err != nil {
		t.Fatal(err)
	}
	if _, err := kc.Get(svc, "acct"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete = %v", err)
	}
}
