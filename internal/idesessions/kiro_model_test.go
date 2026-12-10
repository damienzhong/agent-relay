package idesessions

import (
	"os"
	"path/filepath"
	"testing"
)

// The session's model is read from session.json's modelId (kiro-bridge reads
// the same key for its footer); a session without it has no model.
func TestReadSessionTakesTheModel(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "session.json"),
		[]byte(`{"title":"修登录页","modelId":"claude-opus-5.5","effortLevel":"high"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := readSession(dir)
	if err != nil || s.Model != "claude-opus-5.5" || s.Title != "修登录页" {
		t.Fatalf("readSession = %+v, %v", s, err)
	}
	bare := t.TempDir()
	if err := os.WriteFile(filepath.Join(bare, "session.json"), []byte(`{"title":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if s, _ := readSession(bare); s.Model != "" {
		t.Errorf("no modelId gives model %q", s.Model)
	}
}
