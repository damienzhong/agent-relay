package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// TestRunUsesTheLinesProfile: every executor profile starts at config
// version 1, so a draft profile for another kiro-cli (set up on the setup
// page, not verified yet) has the line's version too; the run must take the
// model and effort of the line's own profile, not the newest row's.
func TestRunUsesTheLinesProfile(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.sql(`UPDATE executor_profile SET model='m-line', effort='low' WHERE id=1`)
	f.sql(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, model, effort, home_dir, updated_at)
		VALUES (9, 'kiro', '/synthetic/draft-cli', 'v', 'm-draft', 'high', '/synthetic/home-9', 0)`)
	f.sql(`INSERT INTO setup_profile (binding_id, executor_profile_id, effective, line_state, updated_at) VALUES (1, 9, 0, 'verifying', 0)`)
	f.send(f.text(chatA, "/new 做点事"))
	f.started(task.Kiro)
	reqs := f.exec[task.Kiro].requests()
	if len(reqs) == 0 || reqs[0].Model != "m-line" || reqs[0].Effort != "low" {
		t.Fatalf("requests %+v, want the line's model m-line and effort low", reqs)
	}
}
