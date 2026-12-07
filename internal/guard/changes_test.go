package guard_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/guard"
)

// fs_write and str_replace report their file for the round's file list:
// fs_write adds a file that does not exist yet and modifies one that does,
// str_replace modifies; other tools report nothing.
func TestActionRequestChanges(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "old.go"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	in := func(tool string, input map[string]any) guard.HookInput {
		b, _ := json.Marshal(input)
		return guard.HookInput{ToolName: tool, ToolInput: b, Cwd: dir}
	}
	for _, c := range []struct {
		name string
		in   guard.HookInput
		want []executor.FileChange
	}{
		{"new file", in("fs_write", map[string]any{"path": "new.go", "text": "x"}), []executor.FileChange{{Path: "new.go", Change: "added"}}},
		{"existing file", in("fs_write", map[string]any{"path": filepath.Join(dir, "old.go"), "text": "y"}),
			[]executor.FileChange{{Path: filepath.Join(dir, "old.go"), Change: "modified"}}},
		{"str_replace", in("str_replace", map[string]any{"path": "old.go", "oldStr": "x", "newStr": "y"}), []executor.FileChange{{Path: "old.go", Change: "modified"}}},
		{"read", in("read_file", map[string]any{"path": "old.go"}), nil},
		{"shell", in("execute_bash", map[string]any{"command": "rm old.go"}), nil},
	} {
		if got := guard.ActionRequest(c.in).Changes; !reflect.DeepEqual(got, c.want) {
			t.Errorf("%s: %+v, want %+v", c.name, got, c.want)
		}
	}
}
