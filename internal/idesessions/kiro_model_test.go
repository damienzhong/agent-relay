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
	if err != nil || s.Model != "claude-opus-5.5" || s.Effort != "high" || s.Title != "修登录页" {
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

// The session's context usage is its last session_metadata contextUsage
// (the IDE's Context Usage); the replies are read as before.
func TestSessionContextPct(t *testing.T) {
	dir := t.TempDir()
	lines := `{"id":"1","payload":{"type":"session_metadata","key":"contextUsage","value":{"usagePercentage":12.5}}}
{"id":"2","payload":{"type":"user","content":"看一下"}}
{"id":"3","payload":{"type":"assistant","operationType":"Say","content":"好了"}}
{"id":"4","payload":{"type":"session_metadata","key":"contextUsage","value":{"usagePercentage":23.4}}}
{"id":"5","payload":{"type":"session_metadata","key":"other","value":{"usagePercentage":99}}}
`
	if err := os.WriteFile(filepath.Join(dir, messagesFile), []byte(lines), 0o600); err != nil {
		t.Fatal(err)
	}
	s := KiroSession{Dir: dir}
	if pct, ok := s.ContextPct(); !ok || pct != 23.4 {
		t.Fatalf("ContextPct = %v, %v", pct, ok)
	}
	if r, err := s.LastReply(); err != nil || r != "好了" {
		t.Fatalf("LastReply = %q, %v", r, err)
	}
	if turns, err := s.LastTurns(5); err != nil || len(turns) != 1 || turns[0].User != "看一下" {
		t.Fatalf("LastTurns = %+v, %v", turns, err)
	}
	empty := KiroSession{Dir: t.TempDir()}
	os.WriteFile(filepath.Join(empty.Dir, messagesFile), []byte(`{"id":"1","payload":{"type":"user","content":"x"}}`+"\n"), 0o600)
	if _, ok := empty.ContextPct(); ok {
		t.Fatal("context usage without a metadata line")
	}
}
