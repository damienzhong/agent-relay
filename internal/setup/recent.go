package setup

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// Recent is a folder the owner recently worked in, as the first screen
// recommends it (R1.4).
type Recent struct {
	Path   string `json:"path"` // real path
	Name   string `json:"name"`
	Source string `json:"source"` // "ide" (Kiro IDE) or "cli" (kiro-cli)
	At     int64  `json:"at"`     // Unix milliseconds of the last use; 0 when unknown
}

// recentMax is how many folders the first screen offers.
const recentMax = 5

// RecentFolders merges the places Kiro records recently opened folders
// (verification/probes.md P51), newest first, without folders that are
// gone, unreadable, temporary, the home folder itself or inside dataDir.
// None of these formats is documented: a file that does not parse is
// skipped.
//
//  1. Kiro IDE's workspaceStorage/<hash>/workspace.json ({"folder": URI}),
//     dated by the state.vscdb next to it;
//  2. Kiro IDE's globalStorage/storage.json: backupWorkspaces.folders and
//     windowsState's windows, dated by the file;
//  3. ~/.kiro/sessions/<hash>/sess_*/session.json: rootPaths and
//     lastModifiedAt (Kiro IDE and Kiro chat sessions);
//  4. ~/.kiro/sessions/cli/*.json: cwd and updated_at (kiro-cli).
func RecentFolders(home, dataDir, tmpDir string) []Recent {
	seen := map[string]*Recent{}
	add := func(path, source string, at time.Time) {
		real, ok := usableFolder(path, home, dataDir, tmpDir)
		if !ok {
			return
		}
		ms := int64(0)
		if !at.IsZero() {
			ms = at.UnixMilli()
		}
		if r := seen[real]; r != nil {
			if ms > r.At {
				r.At = ms
			}
			if r.Source != "ide" && source == "ide" {
				r.Source = "ide"
			}
			return
		}
		seen[real] = &Recent{Path: real, Name: filepath.Base(real), Source: source, At: ms}
	}
	kiro := filepath.Join(home, "Library", "Application Support", "Kiro", "User")
	ideWorkspaces(filepath.Join(kiro, "workspaceStorage"), add)
	ideStorage(filepath.Join(kiro, "globalStorage", "storage.json"), add)
	sessionRoots(filepath.Join(home, ".kiro", "sessions"), add)
	cliSessions(filepath.Join(home, ".kiro", "sessions", "cli"), add)
	out := make([]Recent, 0, len(seen))
	for _, r := range seen {
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].At != out[j].At {
			return out[i].At > out[j].At
		}
		return out[i].Path < out[j].Path
	})
	if len(out) > recentMax {
		out = out[:recentMax]
	}
	return out
}

// usableFolder resolves path and reports whether it may be recommended.
func usableFolder(path, home, dataDir, tmpDir string) (string, bool) {
	if path == "" || !filepath.IsAbs(path) {
		return "", false
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return "", false
	}
	real = filepath.Clean(real)
	if fi, err := os.Stat(real); err != nil || !fi.IsDir() {
		return "", false
	}
	if unix.Access(real, unix.R_OK|unix.X_OK) != nil {
		return "", false
	}
	h := filepath.Clean(home)
	if r, err := filepath.EvalSymlinks(h); err == nil {
		h = r
	}
	if real == "/" || real == h {
		return "", false
	}
	for _, dir := range []string{dataDir, tmpDir, "/tmp", "/private/tmp"} {
		if dir == "" {
			continue
		}
		d := filepath.Clean(dir)
		if r, err := filepath.EvalSymlinks(d); err == nil {
			d = r
		}
		if within(real, d) {
			return "", false
		}
	}
	return real, true
}

// fileURI is the path of a file:// URI, or "".
func fileURI(s string) string {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return ""
	}
	return u.Path
}

func modTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	return fi.ModTime()
}

// readJSON reads a small JSON file into v.
func readSmallJSON(path string, v any) bool {
	fi, err := os.Stat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4<<20 {
		return false
	}
	b, err := os.ReadFile(path)
	return err == nil && json.Unmarshal(b, v) == nil
}

func ideWorkspaces(dir string, add func(string, string, time.Time)) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if !e.IsDir() {
			continue
		}
		var w struct {
			Folder string `json:"folder"`
		}
		if !readSmallJSON(filepath.Join(dir, e.Name(), "workspace.json"), &w) {
			continue
		}
		at := modTime(filepath.Join(dir, e.Name(), "state.vscdb"))
		if at.IsZero() {
			at = modTime(filepath.Join(dir, e.Name()))
		}
		add(fileURI(w.Folder), "ide", at)
	}
}

func ideStorage(path string, add func(string, string, time.Time)) {
	var st struct {
		Backup struct {
			Folders []struct {
				URI string `json:"folderUri"`
			} `json:"folders"`
		} `json:"backupWorkspaces"`
		Windows struct {
			Last struct {
				Folder string `json:"folder"`
			} `json:"lastActiveWindow"`
			Opened []struct {
				Folder string `json:"folder"`
			} `json:"openedWindows"`
		} `json:"windowsState"`
	}
	if !readSmallJSON(path, &st) {
		return
	}
	at := modTime(path)
	add(fileURI(st.Windows.Last.Folder), "ide", at)
	for _, w := range st.Windows.Opened {
		add(fileURI(w.Folder), "ide", at)
	}
	for _, f := range st.Backup.Folders {
		add(fileURI(f.URI), "ide", at)
	}
}

func sessionRoots(dir string, add func(string, string, time.Time)) {
	groups, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, g := range groups {
		if !g.IsDir() || g.Name() == "cli" || g.Name() == "_global" || strings.HasPrefix(g.Name(), ".") {
			continue
		}
		sess, err := os.ReadDir(filepath.Join(dir, g.Name()))
		if err != nil {
			continue
		}
		// Only the newest session of a group: they share the folder.
		var newest time.Time
		var roots []string
		for _, e := range sess {
			if !e.IsDir() || !strings.HasPrefix(e.Name(), "sess_") {
				continue
			}
			var s struct {
				Roots []string `json:"rootPaths"`
				At    string   `json:"lastModifiedAt"`
			}
			if !readSmallJSON(filepath.Join(dir, g.Name(), e.Name(), "session.json"), &s) || len(s.Roots) == 0 {
				continue
			}
			at, err := time.Parse(time.RFC3339Nano, s.At)
			if err != nil {
				at = modTime(filepath.Join(dir, g.Name(), e.Name(), "session.json"))
			}
			if at.After(newest) {
				newest, roots = at, s.Roots
			}
		}
		for _, r := range roots {
			add(r, "ide", newest)
		}
	}
}

func cliSessions(dir string, add func(string, string, time.Time)) {
	ents, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, e := range ents {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		var s struct {
			Cwd string `json:"cwd"`
			At  string `json:"updated_at"`
		}
		if !readSmallJSON(filepath.Join(dir, e.Name()), &s) {
			continue
		}
		at, err := time.Parse(time.RFC3339Nano, s.At)
		if err != nil {
			at = modTime(filepath.Join(dir, e.Name()))
		}
		add(s.Cwd, "cli", at)
	}
}
