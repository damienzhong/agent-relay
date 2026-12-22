package setup

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/team"
)

// The page shows each design screen of each version by its own record:
// a screen kept unchanged in a new version folder and two screens of one
// version with the same content all load; a file replaced after delivery
// or not recorded does not, and attachments still load as recorded.
func TestTeamFileScreensPerVersion(t *testing.T) {
	f, p, project := teamFixture(t)
	handoff := filepath.Join(f.root, ".kiro-out", "need-handoff")
	mustDir(t, handoff)
	p.post(t, teamAPI, team.Change{Action: "create", Name: "合成团队", ModuleName: "账本", Project: project, Handoff: handoff}, 200)
	_, b := p.do("GET", teamAPI, nil)
	var ts []team.Team
	if json.Unmarshal(b, &ts) != nil || len(ts) != 1 {
		t.Fatalf("teams %s", b)
	}
	tm := ts[0]
	files := map[string]string{
		"agentrelay/T-1/design-v1/01-members.png": "PNG 成员页",
		"agentrelay/T-1/design-v1/02-invite.png":  "PNG 邀请 v1",
		"agentrelay/T-1/design-v2/01-members.png": "PNG 成员页", // kept
		"agentrelay/T-1/design-v2/02-invite.png":  "PNG 邀请 v2",
		"agentrelay/T-1/design-v2/03-copy.png":    "PNG 成员页", // same content, same version
		"agentrelay/T-1/design-v2/04-late.png":    "PNG 没登记",
		"agentrelay/T-1/materials/ref.png":        "PNG 附件",
	}
	for rel, body := range files {
		mustDir(t, filepath.Dir(filepath.Join(handoff, rel)))
		if err := os.WriteFile(filepath.Join(handoff, rel), []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	sum := func(rel string) string { return team.Digest([]byte(files[rel])) }
	for _, q := range []string{
		fmt.Sprintf(`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, source_kind, created_at, updated_at)
		 VALUES (1, %d, %d, '需求', '需求', '', 'y', 'sha256:y', 'digest', 'pending', 'b', 1, 3, '[]', 'd1', 'pending', 'need', 0, 0)`, tm.ID, tm.Modules[0].ID),
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (1, 1, 'design', 1, '{}', 1, 'design-v1', 'reported')`,
		`INSERT INTO team_step (id, task_id, kind, member_id, member, round, input_version, state) VALUES (2, 1, 'design', 1, '{}', 2, 'design-v2', 'reported')`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	for _, s := range []struct {
		step int
		rel  string
	}{{1, "agentrelay/T-1/design-v1/01-members.png"}, {1, "agentrelay/T-1/design-v1/02-invite.png"},
		{2, "agentrelay/T-1/design-v2/01-members.png"}, {2, "agentrelay/T-1/design-v2/02-invite.png"}, {2, "agentrelay/T-1/design-v2/03-copy.png"}} {
		if _, err := f.db.Exec(`INSERT INTO team_screen (task_id, step_id, attempt_id, path, sha256, at) VALUES (1, ?, 1, ?, ?, 0)`, s.step, s.rel, sum(s.rel)); err != nil {
			t.Fatal(err)
		}
	}
	// team_artifact keeps one row per content: the first screen only.
	for _, a := range [][2]string{{"design", "agentrelay/T-1/design-v1/01-members.png"}, {"material", "agentrelay/T-1/materials/ref.png"}} {
		if _, err := f.db.Exec(`INSERT OR IGNORE INTO team_artifact (task_id, kind, path, sha256, size, origin, at) VALUES (1, ?, ?, ?, 1, 'manual', 0)`, a[0], a[1], sum(a[1])); err != nil {
			t.Fatal(err)
		}
	}
	get := func(rel string, want int) {
		t.Helper()
		r, b := p.do("GET", fmt.Sprintf("%s?team=%d&task=1&path=%s", teamFileAPI, tm.ID, url.QueryEscape(rel)), nil)
		if r.StatusCode != want {
			t.Fatalf("%s: %d want %d %s", rel, r.StatusCode, want, b)
		}
		if want == 200 && (string(b) != files[rel] || r.Header.Get("Content-Security-Policy") == "") {
			t.Fatalf("%s: %q %v", rel, b, r.Header)
		}
	}
	for _, rel := range []string{"agentrelay/T-1/design-v1/01-members.png", "agentrelay/T-1/design-v1/02-invite.png",
		"agentrelay/T-1/design-v2/01-members.png", "agentrelay/T-1/design-v2/02-invite.png", "agentrelay/T-1/design-v2/03-copy.png", "agentrelay/T-1/materials/ref.png"} {
		get(rel, 200)
	}
	get("agentrelay/T-1/design-v2/04-late.png", 404)
	get("../need-handoff/agentrelay/T-1/design-v2/01-members.png", 404)
	if err := os.WriteFile(filepath.Join(handoff, "agentrelay/T-1/design-v2/02-invite.png"), []byte("PNG 换过"), 0o600); err != nil {
		t.Fatal(err)
	}
	get("agentrelay/T-1/design-v2/02-invite.png", 409)
}
