// Package kiroconfig finds the Kiro hook and MCP configuration files in a
// workspace folder: the files a non-interactive kiro-cli run loads from
// .kiro/hooks/ and .kiro/settings/ and runs outside the sandbox
// (verification/task-1-v4.md P6). The Kiro executor starts only when each
// of them is one the owner let run, with the content the owner saw (its
// SHA-256); the setup page lists them for the owner to read and let run
// (design「Kiro 执行器」工作区里的钩子和 MCP 配置).
//
// The package only reads; it never follows .kiro or a configuration file
// that is a symbolic link.
package kiroconfig

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
)

// Dirs are the folder's subdirectories kiro-cli loads hooks and MCP servers
// from.
var Dirs = []string{".kiro/hooks", ".kiro/settings"}

// IDEHookFile is the IDE completion hook AgentRelay itself writes into a
// folder when the owner turns on IDE completion pushes (R9.3). It is not
// listed: AgentRelay wrote it, and it only runs agentrelay ide-notify.
const IDEHookFile = ".kiro/hooks/agentrelay-ide-done.json"

// Limits: a folder over them cannot be checked, and a file over MaxBytes
// cannot be let run.
const (
	MaxEntries = 10000
	MaxBytes   = 1 << 20
	maxRefs    = 10
)

// ErrTooMany is returned when .kiro/hooks or .kiro/settings has more
// entries than MaxEntries.
var ErrTooMany = errors.New("kiroconfig: too many entries to check")

// Problems that keep a file from being let run.
const (
	ProblemSymlink    = "是符号链接，内容在别处，不能放行"
	ProblemNotFile    = "不是普通文件，不能放行"
	ProblemTooBig     = "超过 1 MB，不能放行"
	ProblemUnreadable = "读不了，不能放行"
)

// File is one configuration file of a folder.
type File struct {
	// Rel is the path below the folder, with forward slashes, for example
	// ".kiro/hooks/format.json".
	Rel string `json:"rel"`
	// Path is the absolute path: the folder's path joined with Rel.
	Path string `json:"path"`
	// SHA256 is the hex SHA-256 of the content; empty when Problem is set.
	SHA256 string `json:"sha256,omitempty"`
	// Problem says why the file cannot be let run at all.
	Problem string `json:"problem,omitempty"`
	// Commands are the commands the file names (a hook's "command", an MCP
	// server's "command" and "args"), for the owner to read before letting
	// it run. Empty when the file is not JSON or names none.
	Commands []string `json:"commands,omitempty"`
	// Refs are files and directories inside the folder that the commands
	// name. The AI may change them, and through them what the hook does
	// outside the sandbox; the page warns about each.
	Refs []string `json:"refs,omitempty"`
	// Hooks are the hooks a hook file defines, with what their author wrote
	// about them, for the page to say in words what each does and when.
	Hooks []Hook `json:"hooks,omitempty"`
	// Servers are the MCP servers an MCP configuration names.
	Servers []string `json:"servers,omitempty"`
}

// Hook is one hook of a hook file as its author wrote it: the page shows
// the description as the author's, not as AgentRelay's word.
type Hook struct {
	Name        string `json:"name,omitempty"`
	Description string `json:"description,omitempty"`
	Trigger     string `json:"trigger,omitempty"` // UserPromptSubmit, PreToolUse, PostFileSave, Stop …
	Matcher     string `json:"matcher,omitempty"` // a tool or file pattern, as written
}

// maxText bounds a hook's name and description on the page.
const maxText = 200

// Scan lists the configuration files of folder (an absolute real path), in
// path order. A folder without .kiro has none. .kiro being a symbolic link
// is reported as a single File with Rel ".kiro" and ProblemSymlink: kiro-cli
// would follow it to files this scan never sees.
func Scan(folder string) ([]File, error) {
	kiroDir := filepath.Join(folder, ".kiro")
	fi, err := os.Lstat(kiroDir)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return nil, nil
	case err != nil:
		return nil, err
	case fi.Mode()&fs.ModeSymlink != 0:
		return []File{{Rel: ".kiro", Path: kiroDir, Problem: ProblemSymlink}}, nil
	case !fi.IsDir():
		return nil, nil
	}
	var out []File
	n := 0
	for _, sub := range Dirs {
		root := filepath.Join(folder, filepath.FromSlash(sub))
		fi, err := os.Lstat(root)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			out = append(out, file(folder, root, fi))
			continue
		}
		err = filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if n++; n > MaxEntries {
				return ErrTooMany
			}
			if d.IsDir() {
				return nil
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			if rel(folder, path) == IDEHookFile && info.Mode().IsRegular() {
				return nil
			}
			out = append(out, file(folder, path, info))
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Rel < out[j].Rel })
	return out, nil
}

func rel(folder, path string) string {
	r, err := filepath.Rel(folder, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(r)
}

// file reads one entry found by Scan; info is from Lstat.
func file(folder, path string, info fs.FileInfo) File {
	f := File{Rel: rel(folder, path), Path: path}
	switch {
	case info.Mode()&fs.ModeSymlink != 0:
		f.Problem = ProblemSymlink
		return f
	case !info.Mode().IsRegular():
		f.Problem = ProblemNotFile
		return f
	case info.Size() > MaxBytes:
		f.Problem = ProblemTooBig
		return f
	}
	b, err := readRegular(path)
	if err != nil {
		f.Problem = ProblemUnreadable
		return f
	}
	sum := sha256.Sum256(b)
	f.SHA256 = hex.EncodeToString(sum[:])
	f.Commands = Commands(b)
	f.Refs = refs(folder, f.Commands)
	f.Hooks, f.Servers = describe(b)
	return f
}

// describe reads a hook file's hooks ("hooks": [{name, description,
// trigger, matcher}], or Kiro IDE's "when": {type, patterns}) and an MCP
// configuration's server names ("mcpServers" keys).
func describe(b []byte) ([]Hook, []string) {
	var v struct {
		Hooks      []json.RawMessage `json:"hooks"`
		When       json.RawMessage   `json:"when"`
		MCPServers map[string]any    `json:"mcpServers"`
	}
	if json.Unmarshal(b, &v) != nil {
		return nil, nil
	}
	var hooks []Hook
	one := func(raw []byte) {
		var h struct {
			Name, Description, Trigger string
			Matcher                    any `json:"matcher"`
			When                       struct {
				Type     string   `json:"type"`
				Patterns []string `json:"patterns"`
			} `json:"when"`
		}
		if json.Unmarshal(raw, &h) != nil {
			return
		}
		x := Hook{Name: clip(h.Name), Description: clip(h.Description), Trigger: clip(h.Trigger)}
		if m, ok := h.Matcher.(string); ok {
			x.Matcher = clip(m)
		}
		if x.Trigger == "" && h.When.Type != "" {
			x.Trigger, x.Matcher = clip(h.When.Type), clip(strings.Join(h.When.Patterns, " "))
		}
		if x != (Hook{}) {
			hooks = append(hooks, x)
		}
	}
	for _, h := range v.Hooks {
		one(h)
	}
	if len(v.Hooks) == 0 && len(v.When) > 0 {
		one(b)
	}
	servers := make([]string, 0, len(v.MCPServers))
	for k := range v.MCPServers {
		servers = append(servers, clip(k))
	}
	sort.Strings(servers)
	if len(servers) == 0 {
		servers = nil
	}
	return hooks, servers
}

// clip trims s and cuts it at maxText characters.
func clip(s string) string {
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > maxText {
		return string(r[:maxText]) + "…"
	}
	return s
}

// readRegular reads path without following a symbolic link put in its
// place after the Lstat, and at most MaxBytes+1 bytes.
func readRegular(path string) ([]byte, error) {
	fh, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return nil, err
	}
	defer fh.Close()
	st, err := fh.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() || st.Size() > MaxBytes {
		return nil, errors.New("kiroconfig: not a small regular file")
	}
	b := make([]byte, st.Size())
	if _, err := fh.ReadAt(b, 0); err != nil && st.Size() > 0 {
		return nil, err
	}
	return b, nil
}

// Commands returns the commands a hook or MCP configuration names: every
// "command" string, followed by the strings of an "args" array next to it.
// Content that is not JSON names none.
func Commands(b []byte) []string {
	var v any
	if json.Unmarshal(b, &v) != nil {
		return nil
	}
	var out []string
	var walk func(any)
	walk = func(v any) {
		switch t := v.(type) {
		case map[string]any:
			if c, ok := t["command"].(string); ok && strings.TrimSpace(c) != "" {
				parts := []string{c}
				if args, ok := t["args"].([]any); ok {
					for _, a := range args {
						if s, ok := a.(string); ok {
							parts = append(parts, s)
						}
					}
				}
				out = append(out, strings.Join(parts, " "))
			}
			keys := make([]string, 0, len(t))
			for k := range t {
				keys = append(keys, k)
			}
			sort.Strings(keys)
			for _, k := range keys {
				walk(t[k])
			}
		case []any:
			for _, e := range t {
				walk(e)
			}
		}
	}
	walk(v)
	return out
}

// refs returns what the commands name inside folder: each word that, as a
// path relative to the folder (the hook's working directory) or as an
// absolute path, is an existing entry below the folder. A word that builds
// a path from a variable cannot be checked and is listed as it is.
func refs(folder string, commands []string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(s string) {
		if !seen[s] && len(out) < maxRefs {
			seen[s] = true
			out = append(out, s)
		}
	}
	for _, c := range commands {
		for _, w := range words(c) {
			if strings.Contains(w, "$") {
				if strings.Contains(w, "/") {
					add(w)
				}
				continue
			}
			p := w
			if !filepath.IsAbs(p) {
				p = filepath.Join(folder, p)
			}
			p = filepath.Clean(p)
			if p == folder || !strings.HasPrefix(p, folder+string(filepath.Separator)) {
				continue
			}
			if _, err := os.Lstat(p); err == nil {
				add(rel(folder, p))
			}
		}
	}
	return out
}

// words splits a command line into the words worth checking as paths:
// shell punctuation and quotes separate words, options are dropped, and
// --opt=value keeps value.
func words(c string) []string {
	f := strings.FieldsFunc(c, func(r rune) bool {
		return strings.ContainsRune(" \t\n\"'`;&|()<>{}", r)
	})
	var out []string
	for _, w := range f {
		if strings.HasPrefix(w, "-") {
			i := strings.IndexByte(w, '=')
			if i < 0 {
				continue
			}
			w = w[i+1:]
		}
		if w != "" && w != "." && !strings.HasPrefix(w, "~") {
			out = append(out, w)
		}
	}
	return out
}

// Untrusted returns the files that keep kiro-cli from starting: those with
// a Problem, and those whose content is not the one trusted maps their
// Path to.
func Untrusted(files []File, trusted map[string]string) []File {
	var out []File
	for _, f := range files {
		if f.Problem != "" || f.SHA256 == "" || trusted[f.Path] != f.SHA256 {
			out = append(out, f)
		}
	}
	return out
}
