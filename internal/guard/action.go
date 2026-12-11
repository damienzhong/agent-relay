package guard

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// ExecutorName is policy.Action.Executor for Kiro.
const ExecutorName = "kiro"

// toolSchema is what one kiro-cli 3.8.2 tool takes: the keys its input may
// have, and the key holding the path it touches. An input with any other
// key is not mapped (it becomes a tool action, which Policy asks about),
// so a field this list does not know can never smuggle in a path.
type toolSchema struct {
	kind    policy.Kind
	keys    []string
	pathKey string // required for read and write kinds
}

// The tools an agent with tools ["read", "write", "shell"] gets in kiro-cli
// 3.8.2 (recorded with real runs, see the testdata of internal/executor/kiro).
var toolSchemas = map[string]toolSchema{
	"read_file":   {kind: policy.KindRead, keys: []string{"path", "offset", "limit"}, pathKey: "path"},
	"fs_write":    {kind: policy.KindWrite, keys: []string{"path", "text"}, pathKey: "path"},
	"str_replace": {kind: policy.KindWrite, keys: []string{"path", "oldStr", "newStr", "replace_all"}, pathKey: "path"},
	// start_in_background: kiro-cli 3.10 (seen with 3.10.2), the same as
	// 3.8.2's run_in_background; the command is graded the same either way.
	"execute_bash": {kind: policy.KindCommand, keys: []string{"command", "cwd", "description", "run_in_background", "start_in_background", "timeout"}},
}

// contextName is a skill or steering name disclose_context may load.
var contextName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9 _.-]{0,127}$`)

// Action maps a hook input to the action Policy grades.
//
//   - read_file, fs_write, str_replace: a read or write of tool_input.path
//     (relative paths are relative to the hook's cwd).
//   - execute_bash: the command, run in tool_input.cwd or the hook's cwd.
//   - disclose_context (the skill loader behind load_resource): a read
//     without a path. It loads a skill or steering file by name into the
//     context; the skills are the ones AgentRelay synced from ~/.kiro/skills
//     or the workspace's own .kiro/skills, both readable anyway.
//   - anything else, or an input that does not fit the tool's schema: a
//     tool action, which Policy grades as undecidable (ask first).
func Action(in HookInput) policy.Action {
	a := policy.Action{Executor: ExecutorName, Cwd: in.Cwd, RawTool: in.ToolName}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(in.ToolInput, &fields); err != nil {
		a.Kind = policy.KindTool
		return a
	}
	if in.ToolName == "disclose_context" {
		var name string
		if len(fields) == 1 && str(fields["name"], &name) && contextName.MatchString(name) {
			a.Kind = policy.KindRead
			return a
		}
		a.Kind = policy.KindTool
		return a
	}
	s, ok := toolSchemas[in.ToolName]
	if !ok || !onlyKeys(fields, s.keys) {
		a.Kind = policy.KindTool
		return a
	}
	switch s.kind {
	case policy.KindCommand:
		var cmd, cwd string
		if !str(fields["command"], &cmd) || cmd == "" {
			a.Kind = policy.KindTool
			return a
		}
		if raw, ok := fields["cwd"]; ok && !isNull(raw) {
			if !str(raw, &cwd) {
				a.Kind = policy.KindTool
				return a
			}
			if cwd != "" {
				a.Cwd = cwd
			}
		}
		a.Kind = policy.KindCommand
		a.Command = cmd
	default:
		var p string
		if !str(fields[s.pathKey], &p) || p == "" {
			a.Kind = policy.KindTool
			return a
		}
		a.Kind = s.kind
		a.Paths = []string{p}
	}
	return a
}

func onlyKeys(fields map[string]json.RawMessage, keys []string) bool {
	for k := range fields {
		found := false
		for _, want := range keys {
			if k == want {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func str(raw json.RawMessage, out *string) bool {
	return raw != nil && json.Unmarshal(raw, out) == nil && !isNull(raw)
}

func isNull(raw json.RawMessage) bool {
	return bytes.Equal(bytes.TrimSpace(raw), []byte("null"))
}

// Fingerprint is the SHA-256 of the tool name, the tool input with its keys
// sorted and the cwd: it only ties audit records and log lines to the call.
func Fingerprint(in HookInput) string {
	var v any
	norm := []byte(in.ToolInput)
	if json.Unmarshal(in.ToolInput, &v) == nil {
		if b, err := json.Marshal(v); err == nil {
			norm = b
		}
	}
	h := sha256.New()
	h.Write([]byte(in.ToolName))
	h.Write([]byte{0})
	h.Write(norm)
	h.Write([]byte{0})
	h.Write([]byte(in.Cwd))
	return hex.EncodeToString(h.Sum(nil))
}

// ActionRequest is what the service hands Callbacks.Judge for a hook input.
// fs_write and str_replace also report their file for the round's file
// list: str_replace modifies it, fs_write adds it when it does not exist
// yet (looked up now, before the tool runs) and modifies it otherwise.
func ActionRequest(in HookInput) executor.ActionRequest {
	a := Action(in)
	req := executor.ActionRequest{Action: a, Fingerprint: Fingerprint(in)}
	if a.Kind == policy.KindWrite && len(a.Paths) == 1 && (in.ToolName == "fs_write" || in.ToolName == "str_replace") {
		change := executor.ChangeModified
		if in.ToolName == "fs_write" {
			p := a.Paths[0]
			if !filepath.IsAbs(p) && a.Cwd != "" {
				p = filepath.Join(a.Cwd, p)
			}
			if _, err := os.Lstat(p); errors.Is(err, fs.ErrNotExist) {
				change = executor.ChangeAdded
			}
		}
		req.Changes = []executor.FileChange{{Path: a.Paths[0], Change: change}}
	}
	return req
}

// UnknownInput reports the input key names of a known tool that are outside
// its schema, sorted; false when the tool is unknown or its input fits.
func UnknownInput(in HookInput) ([]string, bool) {
	sc, ok := toolSchemas[in.ToolName]
	if !ok {
		return nil, false
	}
	fields := map[string]json.RawMessage{}
	if err := json.Unmarshal(in.ToolInput, &fields); err != nil {
		return []string{"(not an object)"}, true
	}
	var out []string
	for k := range fields {
		if !contains(sc.keys, k) {
			out = append(out, safeKey(k))
		}
	}
	sort.Strings(out)
	return out, len(out) > 0
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
