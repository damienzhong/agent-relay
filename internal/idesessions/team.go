package idesessions

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProjectSessions is a metadata-only picker. Limit reads to this project's
// bucket. A multi-root IDE session could expose unrelated project context.
func (k KiroStore) ProjectSessions(project string) ([]KiroSession, error) {
	bucket := filepath.Join(k.Root, HashDir(project))
	fi, err := os.Lstat(bucket)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.IsDir() {
		return nil, ErrNoSession
	}
	dirs, err := os.ReadDir(bucket)
	if err != nil {
		return nil, err
	}
	var result []KiroSession
	for _, d := range dirs {
		if !d.IsDir() {
			continue
		}
		if s, err := k.ProjectSession(project, d.Name()); err == nil {
			result = append(result, s)
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Updated.After(result[j].Updated) })
	return result, nil
}

// ProjectSession revalidates just the selected record when binding. Never
// scan the entire session store inside the configuration write transaction.
func (k KiroStore) ProjectSession(project, id string) (KiroSession, error) {
	if !strings.HasPrefix(id, "sess_") || !idPattern.MatchString(id) {
		return KiroSession{}, ErrNoSession
	}
	bucket := filepath.Join(k.Root, HashDir(project))
	dir := filepath.Join(bucket, id)
	for _, p := range []string{bucket, dir} {
		if info, err := os.Lstat(p); err != nil || !info.IsDir() {
			return KiroSession{}, ErrNoSession
		}
	}
	s, err := readSession(dir)
	if err != nil || s.Step || len(s.WorkspacePaths) != 1 || s.WorkspacePaths[0] != project {
		return KiroSession{}, ErrNoSession
	}
	return s, nil
}

// AvailableForTeam never removes or steals a lease. Missing status, unreadable
// files, even a stale lease require the owner to release or choose another.
func (k KiroStore) AvailableForTeam(s KiroSession, now time.Time) bool {
	if s.Status != "idle" || !idPattern.MatchString(s.ID) {
		return false
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, messagesFile))
	if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < 15*time.Second {
		return false
	}
	for _, suffix := range []string{".lease", ".lease.lock"} {
		if _, err := os.Lstat(filepath.Join(filepath.Dir(k.Root), "session-leases", s.ID+suffix)); !os.IsNotExist(err) {
			return false
		}
	}
	return true
}
