package setup

import (
	"encoding/json"
	"net/http"
	"testing"
)

// 外观 is saved in the background, shown in every view, and changing it
// neither records an audit row nor sends a notice.
func TestConsoleAppearance(t *testing.T) {
	f := newFixture(t)
	fc := &fakeConsole{}
	f.svc.SetConsole(fc)
	p := newPage(t, f)
	p.open()
	if v, _ := p.state(); v.Appearance != "system" {
		t.Fatalf("default appearance %q", v.Appearance)
	}
	for _, c := range []struct{ in, want string }{{"dark", "dark"}, {"light", "light"}, {"system", "system"}} {
		if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "appearance", "value": c.in}}); e != "" {
			t.Fatalf("%s: %s", c.in, e)
		}
		if v, _ := p.state(); v.Appearance != c.want {
			t.Fatalf("%s: view says %q", c.in, v.Appearance)
		}
	}
	if f.svc.Settings().Appearance != "" {
		t.Fatalf("跟随系统 saved as %q", f.svc.Settings().Appearance)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "appearance", "value": "sepia"}}); e == "" {
		t.Fatal("an unknown appearance was accepted")
	}
	if len(fc.notices) != 0 || f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type = 'setting_changed'`) != 0 {
		t.Fatalf("appearance noticed %v or audited", fc.notices)
	}
}

// The overview's 「今天」 counts what the owner's events AgentRelay answered
// by itself, and the team handoffs; the greeting has the owner's name.
func TestConsoleToday(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.cfg.Who = func() (string, string) { return "明忠", "明忠的 MacBook" } })
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('a', 'command', 'applied', ?)`,
		`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('b', 'decision', 'applied', ?)`,
		`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('c', 'message', 'applied', ?)`,
	} {
		if _, err := f.db.Exec(q, now); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO inbound_event (dedup_key, kind, result, received_at) VALUES ('old', 'command', 'applied', ?)`, now-48*3600*1000); err != nil {
		t.Fatal(err)
	}
	p := newPage(t, f)
	p.open()
	var v ConsoleView
	resp, b := p.do(http.MethodGet, "/api/console", nil)
	if resp.StatusCode != 200 || json.Unmarshal(b, &v) != nil {
		t.Fatalf("console: %d %s", resp.StatusCode, b)
	}
	if v.Today.Local != 2 || v.Today.Handoffs != 0 || v.Owner != "明忠" || v.Computer != "明忠的 MacBook" {
		t.Fatalf("today %+v owner %q computer %q", v.Today, v.Owner, v.Computer)
	}
}

// The overview's teams: every team with its modules, and its tasks except
// cancelled ones and those closed before today.
func TestTeamDigest(t *testing.T) {
	f := newFixture(t)
	now := f.clock.Now().UnixMilli()
	for _, q := range []string{
		`INSERT INTO ai_team (id, name, project) VALUES (1, '骑牛记账本', '/p/huiying')`,
		`INSERT INTO team_module (id, team_id, name) VALUES (10, 1, '研发'), (11, 1, '运维')`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	for i, w := range []struct {
		state   string
		updated int64
	}{{"running", now}, {"cancelled", now}, {"closed", now - 48*3600*1000}, {"closed", now}} {
		id := i + 1
		if _, err := f.db.Exec(`INSERT INTO team_task (id, team_id, module_id, title, source, source_file, source_sha, version, version_kind, version_check, basis, round, flow, deliverables, dedupe, state, created_at, updated_at)
			VALUES (?, 1, 10, ?, '送验单', '', '', 'v1', 'digest', 'local', '', 1, 1, '[]', ?, ?, ?, ?)`, id, "任务"+itoa(int64(id)), "d"+itoa(int64(id)), w.state, w.updated, w.updated); err != nil {
			t.Fatal(err)
		}
		if _, err := f.db.Exec(`INSERT INTO team_step (task_id, kind, member_id, member, round, input_version, state) VALUES (?, 'acceptance', 1, '{"id":1,"name":"验收","role":"qa","tool":"kiro"}', 1, 'v1', 'waiting_report')`, id); err != nil {
			t.Fatal(err)
		}
	}
	p := newPage(t, f)
	p.open()
	var ds []TeamDigest
	resp, b := p.do(http.MethodGet, teamDigestAPI, nil)
	if resp.StatusCode != 200 || json.Unmarshal(b, &ds) != nil {
		t.Fatalf("digest: %d %s", resp.StatusCode, b)
	}
	if len(ds) != 1 || ds[0].Name != "骑牛记账本" || len(ds[0].Modules) != 2 || len(ds[0].Works) != 2 {
		t.Fatalf("digest %s", b)
	}
	for _, w := range ds[0].Works {
		if w.ID != 1 && w.ID != 4 {
			t.Fatalf("task %d should be left out: %s", w.ID, b)
		}
	}
}
