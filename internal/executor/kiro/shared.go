package kiro

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"syscall"
	"time"
)

// Sharing the owner's ~/.kiro (「和 IDE 一样」): a run without the sandbox
// uses Executor.IDEHome as KIRO_HOME, whose session directories are links
// to the owner's, so a phone task's session is a Kiro IDE session (the IDE
// lists it, and its IDE sessions are continued in place); its
// settings/mcp.json links the owner's, so the MCP servers configured for
// the IDE are there too (verification: kiro-cli 3.10.2 writes the session
// through the links, and loads the linked mcp.json for an agent with
// includeMcpJson and "@server" tools).
//
// The agent, sandbox.json and cli.json stay AgentRelay's own, in IDEHome:
// the owner's ~/.kiro/settings and ~/.kiro/agents are never written.

// sharedDirs are the directories of the owner's ~/.kiro that IDEHome links.
var sharedDirs = []string{"sessions", "session-leases", "session-index", "session-relationships"}

// prepareShared lays out home for a shared run: agents/ and settings/ of
// its own, the session directories linked to owner's, and settings/mcp.json
// linked to the owner's when it exists. A directory already there in place
// of a link is left alone when it has entries (it is reported).
func prepareShared(home, owner string) error {
	for _, d := range []string{filepath.Join(home, "agents"), filepath.Join(home, "settings")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
	}
	for _, d := range sharedDirs {
		target := filepath.Join(owner, d)
		if err := os.MkdirAll(target, 0o700); err != nil {
			return err
		}
		if err := ensureLink(filepath.Join(home, d), target); err != nil {
			return err
		}
	}
	mcp, link := filepath.Join(owner, "settings", "mcp.json"), filepath.Join(home, "settings", "mcp.json")
	if fi, err := os.Stat(mcp); err == nil && fi.Mode().IsRegular() {
		return ensureLink(link, mcp)
	}
	if fi, err := os.Lstat(link); err == nil && fi.Mode()&fs.ModeSymlink != 0 {
		return os.Remove(link) // the owner removed theirs
	}
	return nil
}

// ensureLink makes path a symlink to target: an empty directory or another
// link in its place is replaced.
func ensureLink(path, target string) error {
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
	case err != nil:
		return err
	case fi.Mode()&fs.ModeSymlink != 0:
		if cur, err := os.Readlink(path); err == nil && cur == target {
			return nil
		}
		if err := os.Remove(path); err != nil {
			return err
		}
	case fi.IsDir():
		if err := os.Remove(path); err != nil { // only an empty one
			return errors.New("kiro: " + path + " is a directory with entries, not linked to " + target)
		}
	default:
		if err := os.Remove(path); err != nil {
			return err
		}
	}
	return os.Symlink(target, path)
}

// mcpServers are the names of the MCP servers the files configure and do
// not mark disabled, for the agent's "@server" tools.
func mcpServers(files ...string) []string {
	seen := map[string]bool{}
	var out []string
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		var v struct {
			MCPServers map[string]struct {
				Disabled bool `json:"disabled"`
			} `json:"mcpServers"`
		}
		if json.Unmarshal(b, &v) != nil {
			continue
		}
		for name, s := range v.MCPServers {
			if !s.Disabled && plainValue.MatchString(name) && !seen[name] {
				seen[name] = true
				out = append(out, name)
			}
		}
	}
	sort.Strings(out)
	return out
}

// sessionDir is the directory of session id under home's sessions, ""
// when there is none.
func sessionDir(home, id string) string {
	if id == "" {
		return ""
	}
	m, _ := filepath.Glob(filepath.Join(home, "sessions", "*", id, "session.json"))
	if len(m) == 0 {
		return ""
	}
	return filepath.Dir(m[0])
}

// carrySession copies session id from from's sessions into home's, under
// the hash of workspace, when only from has it: a task started under the
// other mode is continued, not started over.
func carrySession(home, from, workspace, id string) {
	if id == "" || sessionDir(home, id) != "" {
		return
	}
	src := sessionDir(from, id)
	if src == "" {
		return
	}
	dst := filepath.Join(home, "sessions", hashDir(workspace), id)
	if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
		return
	}
	if err := copyDir(src, dst); err != nil {
		os.RemoveAll(dst)
	}
}

// hashDir is the directory Kiro keeps a working directory's sessions in:
// the first 16 hex digits of the SHA-256 of its real path.
func hashDir(realPath string) string {
	sum := sha256.Sum256([]byte(realPath))
	return hex.EncodeToString(sum[:])[:16]
}

func copyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(src, p)
		to := filepath.Join(dst, rel)
		switch {
		case d.IsDir():
			return os.MkdirAll(to, 0o700)
		case !d.Type().IsRegular():
			return nil
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		defer in.Close()
		out, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err != nil {
			return err
		}
		if _, err := io.Copy(out, in); err != nil {
			out.Close()
			return err
		}
		return out.Close()
	})
}

// The takeover of a session the Kiro IDE has loaded, as kiro-bridge does
// it: kiro-cli refuses a session another program holds
// (SessionHeldElsewhereError), and the IDE checks its lease every 30
// seconds; once the lease is gone it stops writing, marks its copy stale
// and reads the whole record again on its next message.
var (
	takeoverWait = 35 * time.Second // the IDE noticed its lease is gone
	idleWait     = 90 * time.Second // the session stopped running in the IDE
	idlePoll     = 3 * time.Second
)

// ideClient is the lease clientName of the Kiro IDE.
const ideClient = "kiro-ide"

type lease struct {
	PID        int    `json:"pid"`
	ClientName string `json:"clientName"`
}

// holder is who holds session id now: ideClient, another program's name,
// or "" when nobody (no lease, or its process is gone).
func holder(home, id string) string {
	b, err := os.ReadFile(filepath.Join(home, "session-leases", id+".lease"))
	if err != nil {
		return ""
	}
	var l lease
	if json.Unmarshal(b, &l) != nil || l.PID <= 0 {
		return ""
	}
	if err := syscall.Kill(l.PID, 0); err != nil && !errors.Is(err, syscall.EPERM) {
		return "" // its process is gone
	}
	if l.ClientName == "" {
		return "another program"
	}
	return l.ClientName
}

// busy reports whether the session may be running in the IDE: its status is
// in_progress, or its record was written in the last 15 seconds.
func busy(dir string) bool {
	if dir == "" {
		return false
	}
	var m struct {
		Status string `json:"status"`
	}
	if b, err := os.ReadFile(filepath.Join(dir, "session.json")); err == nil && json.Unmarshal(b, &m) == nil && m.Status == "in_progress" {
		return true
	}
	fi, err := os.Stat(filepath.Join(dir, "messages.jsonl"))
	return err == nil && time.Since(fi.ModTime()) < 15*time.Second
}

// takeover makes session id free for kiro-cli: when the IDE holds it, waits
// until it is idle (idleWait), removes the IDE's lease under Kiro's lock
// file and waits takeoverWait for the IDE to let go. wait is called once
// before the waiting starts. It returns "" when kiro-cli may run, otherwise
// ErrSessionInIDE.
func takeover(ctx context.Context, home, id string, wait func()) string {
	h := holder(home, id)
	if h == "" {
		return ""
	}
	if h != ideClient {
		return ErrSessionInIDE
	}
	if wait != nil {
		wait()
	}
	dir := sessionDir(home, id)
	deadline := time.Now().Add(idleWait)
	for busy(dir) {
		if time.Now().After(deadline) || !sleep(ctx, idlePoll) {
			return ErrSessionInIDE
		}
	}
	leaseFile := filepath.Join(home, "session-leases", id+".lease")
	lock := leaseFile + ".lock"
	stamp, _ := json.Marshal(map[string]any{"v": 1, "pid": os.Getpid(), "clientName": "agentrelay",
		"acquiredAt": time.Now().UTC().Format("2006-01-02T15:04:05.000Z")})
	got := false
	for i := 0; i < 10 && !got; i++ {
		f, err := os.OpenFile(lock, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
		if err == nil {
			_, _ = f.Write(stamp)
			f.Close()
			got = true
			break
		}
		if !sleep(ctx, 500*time.Millisecond) {
			return ErrSessionInIDE
		}
	}
	if !got {
		return ErrSessionInIDE
	}
	h = holder(home, id)
	if h == ideClient {
		_ = os.Remove(leaseFile)
	}
	_ = os.Remove(lock)
	switch {
	case h == "":
		return ""
	case h != ideClient:
		return ErrSessionInIDE
	}
	if !sleep(ctx, takeoverWait) {
		return ErrSessionInIDE
	}
	if holder(home, id) != "" || busy(dir) {
		return ErrSessionInIDE
	}
	return ""
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}

// ideModel is the model a session records (session.json modelId and its
// display), read before kiro-cli continues it.
type ideModel struct {
	ID      string
	Display json.RawMessage
}

func readModel(dir string) (ideModel, bool) {
	if dir == "" {
		return ideModel{}, false
	}
	b, err := os.ReadFile(filepath.Join(dir, "session.json"))
	if err != nil {
		return ideModel{}, false
	}
	var m struct {
		ModelID string          `json:"modelId"`
		Display json.RawMessage `json:"contextSnapshotModelDisplay"`
	}
	if json.Unmarshal(b, &m) != nil || m.ModelID == "" {
		return ideModel{}, false
	}
	return ideModel{ID: m.ModelID, Display: m.Display}, true
}

// restoreModel puts the session's model back after kiro-cli continued it
// with another one (kiro-cli writes its own into session.json), so the IDE
// goes on with the model chosen there. A session running again is left.
func restoreModel(dir string, m ideModel) {
	path := filepath.Join(dir, "session.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return
	}
	var v map[string]json.RawMessage
	if json.Unmarshal(b, &v) != nil {
		return
	}
	var cur struct {
		Status  string `json:"status"`
		ModelID string `json:"modelId"`
	}
	_ = json.Unmarshal(b, &cur)
	if cur.Status == "in_progress" || cur.ModelID == m.ID {
		return
	}
	id, _ := json.Marshal(m.ID)
	v["modelId"] = id
	if len(m.Display) > 0 {
		v["contextSnapshotModelDisplay"] = m.Display
	}
	out, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		return
	}
	tmp := path + ".agentrelay-tmp"
	if os.WriteFile(tmp, out, 0o600) == nil {
		_ = os.Rename(tmp, path)
	}
}
