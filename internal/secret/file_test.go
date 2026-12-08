package secret

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestFileRoundTrip(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	f := NewFile(dir)
	if _, err := f.Get("agentrelay.lark", "cli_synthetic"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get on a missing file = %v, want ErrNotFound", err)
	}
	if err := f.Delete("agentrelay.lark", "cli_synthetic"); err != nil {
		t.Fatalf("Delete on a missing file = %v", err)
	}
	for _, v := range []string{`va lue "quoted" \slash`, "second-synthetic-value"} {
		if err := f.Set("agentrelay.lark", "cli_synthetic", v); err != nil {
			t.Fatal(err)
		}
		if got, err := f.Get("agentrelay.lark", "cli_synthetic"); err != nil || got != v {
			t.Fatalf("Get = %q, %v; want %q", got, err, v)
		}
	}
	if err := f.Set("agentrelay.dingtalk", "ding_synthetic", "synthetic-dt"); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"two\nlines", "carriage\rreturn", ""} {
		if err := f.Set("agentrelay.lark", "x", bad); err == nil {
			t.Errorf("value %q accepted", bad)
		}
	}
	for _, k := range [][2]string{{"", "a"}, {"s", ""}, {"a/b", "c"}} {
		if err := f.Set(k[0], k[1], "v"); err == nil {
			t.Errorf("key %q/%q accepted", k[0], k[1])
		}
	}
	// The design's format: one object, "<service>/<account>" → secret.
	b, err := os.ReadFile(filepath.Join(dir, FileName))
	if err != nil {
		t.Fatal(err)
	}
	var m map[string]string
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	if len(m) != 2 || m["agentrelay.lark/cli_synthetic"] != "second-synthetic-value" || m["agentrelay.dingtalk/ding_synthetic"] != "synthetic-dt" {
		t.Errorf("file = %v", m)
	}
	if err := f.Delete("agentrelay.lark", "cli_synthetic"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Get("agentrelay.lark", "cli_synthetic"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get after Delete = %v", err)
	}
	if v, err := f.Get("agentrelay.dingtalk", "ding_synthetic"); err != nil || v != "synthetic-dt" {
		t.Errorf("the other entry = %q, %v", v, err)
	}
}

// TestFileModeAndAtomicWrite: the file is 0600 (also when an older one was
// wider), every write replaces it through a temporary file in the same
// directory, which is 0600 too and gone afterwards.
func TestFileModeAndAtomicWrite(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte(`{"agentrelay.lark/old":"synthetic-old"}`), 0o644); err != nil {
		t.Fatal(err)
	}
	before, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	f := NewFile(dir)
	if err := f.Set("agentrelay.lark", "cli_synthetic", "synthetic-new"); err != nil {
		t.Fatal(err)
	}
	after, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if after.Mode().Perm() != 0o600 {
		t.Errorf("mode %v, want 0600", after.Mode().Perm())
	}
	if os.SameFile(before, after) {
		t.Error("the file was written in place, not replaced by a rename")
	}
	if v, _ := f.Get("agentrelay.lark", "old"); v != "synthetic-old" {
		t.Errorf("the earlier entry was lost: %q", v)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 1 {
		t.Errorf("left in the directory: %v", entries)
	}

	// The temporary file: same directory, 0600, while it is written.
	tmpDir := filepath.Join(dir, "probe")
	g := NewFile(tmpDir)
	if err := g.Set("s", "a", "synthetic"); err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(tmpDir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("created data directory: %v, %v", fi, err)
	}
	stop := make(chan struct{})
	seen := make(chan os.FileMode, 1)
	go func() {
		for {
			select {
			case <-stop:
				return
			default:
			}
			es, _ := os.ReadDir(tmpDir)
			for _, e := range es {
				if strings.HasSuffix(e.Name(), ".tmp") {
					if fi, err := e.Info(); err == nil {
						select {
						case seen <- fi.Mode().Perm():
						default:
						}
					}
				}
			}
		}
	}()
	for i := 0; i < 300; i++ {
		if err := g.Set("s", "a", fmt.Sprintf("synthetic-%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	close(stop)
	select {
	case m := <-seen:
		if m != 0o600 {
			t.Errorf("temporary file mode %v, want 0600", m)
		}
	default:
		t.Log("never caught the temporary file (fast disk); its mode is set before the value is written")
	}
}

// TestFileDamaged: a damaged file is not overwritten.
func TestFileDamaged(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, FileName)
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	f := NewFile(dir)
	if _, err := f.Get("s", "a"); err == nil || errors.Is(err, ErrNotFound) {
		t.Errorf("Get on a damaged file = %v", err)
	}
	if err := f.Set("s", "a", "synthetic"); err == nil {
		t.Error("Set wrote over a damaged file")
	}
	if b, _ := os.ReadFile(path); string(b) != "{not json" {
		t.Errorf("file now %q", b)
	}
}

func TestFileConcurrent(t *testing.T) {
	f := NewFile(t.TempDir())
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := f.Set("agentrelay.lark", fmt.Sprintf("app%d", i), fmt.Sprintf("synthetic-%d", i)); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	for i := 0; i < 20; i++ {
		if v, err := f.Get("agentrelay.lark", fmt.Sprintf("app%d", i)); err != nil || v != fmt.Sprintf("synthetic-%d", i) {
			t.Errorf("app%d = %q, %v", i, v, err)
		}
	}
}
