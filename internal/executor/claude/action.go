package claude

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// ExecutorName is policy.Action.Executor for Claude Code.
const ExecutorName = "claude"

// toolSchema is what one tool takes: the keys its input may have and the
// key holding the path it touches. An input with any other key is not
// mapped (it becomes a tool action, which Policy asks about), so a field
// this list does not know can never smuggle in a path.
type toolSchema struct {
	kind    policy.Kind
	keys    []string
	pathKey string
}

// The inputs of Claude Code 2.1.346's tools, from the probe's can_use_tool
// requests and the tools' schemas.
var toolSchemas = map[string]toolSchema{
	"Bash":  {kind: policy.KindCommand, keys: []string{"command", "description", "timeout", "run_in_background"}},
	"Read":  {kind: policy.KindRead, keys: []string{"file_path", "offset", "limit", "pages"}, pathKey: "file_path"},
	"Write": {kind: policy.KindWrite, keys: []string{"file_path", "content"}, pathKey: "file_path"},
	"Edit":  {kind: policy.KindWrite, keys: []string{"file_path", "old_string", "new_string", "replace_all"}, pathKey: "file_path"},
}

// networkTool is the sandbox's request to reach a host from a command. The
// network is on for Claude Code as for Codex (its permission profile turns
// network.enabled on): the executor accepts these itself.
const networkTool = "SandboxNetworkAccess"

func fingerprint(tool string, input json.RawMessage, cwd string) string {
	h := sha256.Sum256([]byte(tool + "\x00" + string(input) + "\x00" + cwd))
	return hex.EncodeToString(h[:])
}

// actionRequest maps a can_use_tool request to the action Policy grades.
// Commands run in the workspace: Claude Code keeps a shell whose directory
// may change between calls, which the request does not say, so the
// workspace is the cwd Policy sees (Policy resolves paths in the command
// against it, and the sandbox still holds for the real directory).
func actionRequest(tool string, input json.RawMessage, workspace, requestID, toolUseID string) executor.ActionRequest {
	a := policy.Action{Executor: ExecutorName, Kind: policy.KindTool, Cwd: workspace, RawTool: tool}
	req := executor.ActionRequest{Fingerprint: fingerprint(tool, input, workspace), RequestID: requestID, ItemID: toolUseID}
	fields := map[string]json.RawMessage{}
	s, ok := toolSchemas[tool]
	if !ok || json.Unmarshal(input, &fields) != nil {
		req.Action = a
		return req
	}
	if tool == "Bash" {
		if _, ok := fields["dangerouslyDisableSandbox"]; ok {
			// Leaving the sandbox: never granted (deny.sandbox-bypass).
			a.Kind = policy.KindPermission
			a.Command = string(input)
			req.Action = a
			return req
		}
	}
	if !onlyKeys(fields, s.keys) {
		req.Action = a
		return req
	}
	switch s.kind {
	case policy.KindCommand:
		var cmd string
		if !str(fields["command"], &cmd) || cmd == "" {
			break
		}
		a.Kind, a.Command = policy.KindCommand, cmd
	case policy.KindRead, policy.KindWrite:
		var p string
		if !str(fields[s.pathKey], &p) || p == "" {
			break
		}
		if !filepath.IsAbs(p) {
			p = filepath.Join(workspace, p)
		}
		p = filepath.Clean(p)
		a.Kind, a.Paths = s.kind, []string{p}
		if s.kind == policy.KindWrite {
			change := executor.ChangeModified
			if _, err := os.Lstat(p); os.IsNotExist(err) {
				change = executor.ChangeAdded
			}
			req.Changes = []executor.FileChange{{Path: p, Change: change}}
		}
	}
	req.Action = a
	return req
}

func onlyKeys(fields map[string]json.RawMessage, keys []string) bool {
	allowed := map[string]bool{}
	for _, k := range keys {
		allowed[k] = true
	}
	for k := range fields {
		if !allowed[k] {
			return false
		}
	}
	return true
}

func str(raw json.RawMessage, out *string) bool {
	return raw != nil && json.Unmarshal(raw, out) == nil
}
