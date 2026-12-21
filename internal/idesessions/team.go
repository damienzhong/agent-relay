package idesessions

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// ProjectSessions is a metadata-only picker. Limit reads to this project's
// bucket. A multi-root IDE session could expose unrelated project context.
func (k KiroStore) ProjectSessions(project string) ([]KiroSession, error) {
	return k.TeamSessions([]string{project})
}

// ProjectSession revalidates just the selected record when binding. Never
// scan the entire session store inside the configuration write transaction.
func (k KiroStore) ProjectSession(project, id string) (KiroSession, error) {
	return k.TeamSession([]string{project}, id)
}

// TeamSessions lists the sessions opened on one of folders: the project
// and the folders that contain it (team.SessionFolders), each read only
// from its own bucket. A session must have exactly one workspace path, the
// folder whose bucket holds it; multi-root sessions are never listed.
// Newest first; only metadata is read.
func (k KiroStore) TeamSessions(folders []string) ([]KiroSession, error) {
	var result []KiroSession
	for _, folder := range folders {
		bucket := filepath.Join(k.Root, HashDir(folder))
		fi, err := os.Lstat(bucket)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !fi.IsDir() {
			continue
		}
		dirs, err := os.ReadDir(bucket)
		if err != nil {
			return nil, err
		}
		for _, d := range dirs {
			if !d.IsDir() {
				continue
			}
			if s, err := k.session(folder, d.Name()); err == nil {
				result = append(result, s)
			}
		}
	}
	sort.SliceStable(result, func(i, j int) bool { return result[i].Updated.After(result[j].Updated) })
	return result, nil
}

// TeamSession revalidates one session id against folders (see
// TeamSessions): the first folder whose bucket holds it with that folder
// as its only workspace path.
func (k KiroStore) TeamSession(folders []string, id string) (KiroSession, error) {
	if !strings.HasPrefix(id, "sess_") || !idPattern.MatchString(id) {
		return KiroSession{}, ErrNoSession
	}
	for _, folder := range folders {
		if s, err := k.session(folder, id); err == nil {
			return s, nil
		}
	}
	return KiroSession{}, ErrNoSession
}

// session reads session id from folder's bucket; it must have been opened
// on folder alone.
func (k KiroStore) session(folder, id string) (KiroSession, error) {
	if !strings.HasPrefix(id, "sess_") || !idPattern.MatchString(id) || folder == "" {
		return KiroSession{}, ErrNoSession
	}
	bucket := filepath.Join(k.Root, HashDir(folder))
	dir := filepath.Join(bucket, id)
	for _, p := range []string{bucket, dir} {
		if info, err := os.Lstat(p); err != nil || !info.IsDir() {
			return KiroSession{}, ErrNoSession
		}
	}
	s, err := readSession(dir)
	if err != nil || s.Step || len(s.WorkspacePaths) != 1 || s.WorkspacePaths[0] != folder {
		return KiroSession{}, ErrNoSession
	}
	return s, nil
}

// TeamUse is whether a session may be bound to an AI team member.
type TeamUse int

const (
	TeamBlocked TeamUse = iota // in use elsewhere, generating, or its state unknown
	TeamFree                   // idle, nobody holds it
	// TeamIDEIdle: the Kiro IDE holds its lease (it does for every session
	// it loaded, until it quits) but it is idle and quiet. A dispatch takes
	// it over from the IDE (executor/kiro takeover); binding never touches
	// the lease.
	TeamIDEIdle
)

// ideClient is the lease clientName of the Kiro IDE (executor/kiro).
const ideClient = "kiro-ide"

// TeamUse never removes or steals a lease. A session may be bound when it
// is idle (status idle, its record not written in the last 15 seconds)
// and either nobody holds it or the Kiro IDE does. A lease of another
// program, a lease being taken (.lease.lock), a lease that cannot be read,
// a missing status or unreadable files block it.
func (k KiroStore) TeamUse(s KiroSession, now time.Time) TeamUse {
	if s.Status != "idle" || !idPattern.MatchString(s.ID) {
		return TeamBlocked
	}
	fi, err := os.Lstat(filepath.Join(s.Dir, messagesFile))
	if err != nil || !fi.Mode().IsRegular() || now.Sub(fi.ModTime()) < 15*time.Second {
		return TeamBlocked
	}
	leases := filepath.Join(filepath.Dir(k.Root), "session-leases")
	if _, err := os.Lstat(filepath.Join(leases, s.ID+".lease.lock")); !os.IsNotExist(err) {
		return TeamBlocked
	}
	file := filepath.Join(leases, s.ID+".lease")
	fi, err = os.Lstat(file)
	if os.IsNotExist(err) {
		return TeamFree
	}
	if err != nil || !fi.Mode().IsRegular() || fi.Size() > 4096 {
		return TeamBlocked
	}
	b, err := os.ReadFile(file)
	if err != nil {
		return TeamBlocked
	}
	var l struct {
		ClientName string `json:"clientName"`
	}
	if json.Unmarshal(b, &l) != nil || l.ClientName != ideClient {
		return TeamBlocked
	}
	return TeamIDEIdle
}

// AvailableForTeam reports whether s may be bound (TeamUse is not
// TeamBlocked).
func (k KiroStore) AvailableForTeam(s KiroSession, now time.Time) bool {
	return k.TeamUse(s, now) != TeamBlocked
}
