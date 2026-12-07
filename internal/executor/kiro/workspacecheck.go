package kiro

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// Limits of the workspace checks; a workspace over them is refused, since
// it cannot be checked.
const (
	maxCheckEntries   = 10000
	maxAgentFileBytes = 1 << 20
)

// errOverLimit marks a tree too big to check.
var errOverLimit = errors.New("kiro: too many entries to check")

// IDEHookFile is the IDE completion hook AgentRelay itself writes into a
// workspace when the owner turns on IDE completion pushes (R9.3). The check
// below skips it, so it never keeps kiro-cli from starting.
const IDEHookFile = ".kiro/hooks/agentrelay-ide-done.json"

// checkWorkspace returns "" when kiro-cli may start in workspace, otherwise
// the ErrorCode of why not (design「Kiro 执行器」):
//
//   - ErrConfigInWorkspace: .kiro/hooks/ or .kiro/settings/ holds any file
//     other than IDEHookFile. A
//     non-interactive run loads them whatever the agent says and runs the
//     hooks and MCP servers outside the sandbox (verification/task-1-v4.md
//     P6). A symlink in their place counts as a file.
//   - ErrAgentOverride: .kiro/agents/ has a file whose name, or whose
//     declared agent name, starts with "agentrelay" (any case): it would
//     replace the dedicated agent and its hook (task-1-v3.md).
//
// .kiro itself being a symlink counts as ErrConfigInWorkspace: kiro-cli would
// follow it to configuration this check never sees.
func checkWorkspace(workspace string) string {
	kiroDir := filepath.Join(workspace, ".kiro")
	fi, err := os.Lstat(kiroDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return ""
	case err != nil:
		return ErrConfigInWorkspace
	case fi.Mode()&fs.ModeSymlink != 0:
		return ErrConfigInWorkspace
	case !fi.IsDir():
		return ""
	}
	for _, sub := range []string{"hooks", "settings"} {
		has, err := hasFiles(filepath.Join(kiroDir, sub), filepath.Join(workspace, IDEHookFile))
		if err != nil || has {
			return ErrConfigInWorkspace
		}
	}
	if override, err := agentOverride(filepath.Join(kiroDir, "agents")); err != nil || override {
		return ErrAgentOverride
	}
	return ""
}

// hasFiles reports whether dir (not followed if it is a symlink) holds
// anything but directories and the regular file skip.
func hasFiles(dir, skip string) (bool, error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !fi.IsDir() {
		return true, nil
	}
	n := 0
	found := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxCheckEntries {
			return errOverLimit
		}
		if d.IsDir() || (path == skip && d.Type().IsRegular()) {
			return nil
		}
		found = true
		return fs.SkipAll
	})
	return found, err
}

// agentOverride reports whether dir has an agent named agentrelay*. Files
// are read through symlinks, as kiro-cli would read them.
func agentOverride(dir string) (bool, error) {
	fi, err := os.Lstat(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if fi.Mode()&fs.ModeSymlink != 0 {
		// The directory kiro-cli would read is elsewhere; refuse rather
		// than follow it.
		return true, nil
	}
	if !fi.IsDir() {
		return false, nil
	}
	n := 0
	override := false
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if n++; n > maxCheckEntries {
			return errOverLimit
		}
		if path == dir {
			return nil
		}
		if reservedName(d.Name()) {
			override = true
			return fs.SkipAll
		}
		if d.IsDir() {
			return nil
		}
		st, err := os.Stat(path)
		if err == nil && st.IsDir() {
			// A symlink to a directory: kiro-cli might follow it.
			override = true
			return fs.SkipAll
		}
		if err != nil || !st.Mode().IsRegular() {
			return nil // kiro-cli cannot load it either
		}
		if st.Size() > maxAgentFileBytes {
			return errOverLimit
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		if declaresReservedName(b) {
			override = true
			return fs.SkipAll
		}
		return nil
	})
	return override, err
}

func reservedName(name string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(name)), "agentrelay")
}

var (
	// A name key anywhere: JSON "name": "…", YAML name: …, flow mappings.
	anyNameRE = regexp.MustCompile(`(?i)\bname["']?\s*:\s*["']?\s*agentrelay`)
	// A YAML name line and its value, to look for escapes and block scalars.
	nameLineRE = regexp.MustCompile(`(?im)^\s*["']?name["']?\s*:(.*)$`)
)

// declaresReservedName reports whether an agent file (JSON, or Markdown
// with YAML front matter) names its agent agentrelay*, or names it in a
// way this check cannot read for sure (escapes, block scalars).
func declaresReservedName(b []byte) bool {
	var obj map[string]any
	if json.Unmarshal(b, &obj) == nil {
		name, _ := obj["name"].(string)
		return reservedName(name)
	}
	if anyNameRE.Match(b) {
		return true
	}
	for _, m := range nameLineRE.FindAllSubmatch(b, -1) {
		v := strings.TrimSpace(string(m[1]))
		v = strings.Trim(v, `"'`)
		if strings.ContainsAny(v, `\&*!|>`) || reservedName(v) {
			return true
		}
	}
	return false
}
