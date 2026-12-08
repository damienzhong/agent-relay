package setup

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

// activeLine walks the wizard to an active line and the configured view;
// it returns the line.
func (f *fixture) activeLine() Line {
	f.t.Helper()
	f.walkToWorkspace()
	f.finishWizard()
	f.do(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})
	v := f.settled()
	if v.Mode != "configured" || len(v.Configured.Lines) != 1 {
		f.t.Fatalf("configured view: %+v", v)
	}
	return v.Configured.Lines[0].Line
}

// rows is a query's rows as one string, to compare before and after.
func (f *fixture) rows(q string, args ...any) string {
	f.t.Helper()
	rs, err := f.db.Query(q, args...)
	if err != nil {
		f.t.Fatal(err)
	}
	defer rs.Close()
	cols, _ := rs.Columns()
	var b strings.Builder
	for rs.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rs.Scan(ptrs...); err != nil {
			f.t.Fatal(err)
		}
		j, _ := json.Marshal(vals)
		b.Write(j)
		b.WriteByte('\n')
	}
	return b.String()
}

// seedHistory gives the line's binding a chat state and a task.
func (f *fixture) seedHistory(bindingID int64) {
	f.t.Helper()
	for _, q := range []string{
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES (90, 'kiro', 'hist', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
			VALUES (900, 900, 'lark', ?, 1, 'kiro', 1, 90, 'message', 0, 0)`,
		`INSERT INTO chat_state (binding_id, current_task_id, new_task_next, list_cache, updated_at) VALUES (?, 900, 0, '{"1":"s"}', 7)`,
	} {
		var err error
		if strings.Contains(q, "?") {
			_, err = f.db.Exec(q, bindingID)
		} else {
			_, err = f.db.Exec(q)
		}
		if err != nil {
			f.t.Fatalf("%s: %v", q, err)
		}
	}
}

const newSecret = "sk-synthetic-ROTATED-77c1"

// TestReconfigureSameApp: the line's card offers 「重新配置应用」, and shows
// it at once with the reason when the secret is missing; the flow has only
// the credential step; the same App ID updates the secret and is back at
// 「已配置」 with the binding, its task and its chat state unchanged; the
// page and the logs never have the secret.
func TestReconfigureSameApp(t *testing.T) {
	f := newFixture(t)
	l := f.activeLine()
	f.seedHistory(l.BindingID)
	before := f.rows(`SELECT * FROM binding ORDER BY id`) + f.rows(`SELECT * FROM setup_profile ORDER BY id`) +
		f.rows(`SELECT * FROM chat_state ORDER BY binding_id`) + f.rows(`SELECT * FROM task ORDER BY id`)

	lv := f.settled().Configured.Lines[0]
	if !lv.CanReconfigure || lv.ReconfigureText != "" {
		t.Fatalf("online line: can %v text %q", lv.CanReconfigure, lv.ReconfigureText)
	}
	f.ch.setConn("app_synthetic", "secret_missing")
	lv = f.settled().Configured.Lines[0]
	if lv.Offline != "secret_missing" || !strings.Contains(lv.ReconfigureText, "重新配置应用") {
		t.Fatalf("secret missing: offline %q text %q", lv.Offline, lv.ReconfigureText)
	}

	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "reconfigure", "id": itoa(l.ID)}})
	v := f.settled()
	if v.Mode != "wizard" || len(v.Stages) != 1 || v.Stages[0].Name != "重新配置应用" || len(v.Stages[0].Steps) != 1 ||
		v.Stages[0].Steps[0].Key != "lark/cred" || v.Resume != "lark/cred" {
		t.Fatalf("reconfigure view: %+v", v.Stages)
	}
	if s := v.Stages[0].Steps[0]; s.Done || s.CanNext || s.Result != nil || s.Form[1].Saved != "" {
		t.Fatalf("the credential step does not start empty: %+v", s)
	}
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_synthetic", "app_secret": newSecret}); err != nil {
		t.Fatal(err)
	}
	f.ch.setConn("app_synthetic", "") // the provider reconnected with it
	if got := f.secrets.get("agentrelay.lark", "app_secret"); got != newSecret {
		t.Fatalf("secret %q", got)
	}
	v = f.settled()
	if v.Mode != "configured" {
		t.Fatalf("not back at 已配置: %s %+v", v.Mode, v.Flow)
	}
	lv = v.Configured.Lines[0]
	if lv.ReconfigureText != "" || lv.ReconfigureResult == nil || !lv.ReconfigureResult.Passed() || lv.State != StateActive {
		t.Fatalf("line after: %+v", lv)
	}
	after := f.rows(`SELECT * FROM binding ORDER BY id`) + f.rows(`SELECT * FROM setup_profile ORDER BY id`) +
		f.rows(`SELECT * FROM chat_state ORDER BY binding_id`) + f.rows(`SELECT * FROM task ORDER BY id`)
	if after != before {
		t.Fatalf("binding, line, chat state or task changed:\n%s\nwant\n%s", after, before)
	}
	page, _ := json.Marshal(v)
	if strings.Contains(string(page), newSecret) || strings.Contains(f.logs.text(), newSecret) {
		t.Fatal("the secret is on the page or in the logs")
	}
}

// TestReconfigureOtherAppAbandoned: another App ID goes on to the
// channel's remaining steps; going back leaves the line, its binding and
// its executor as they were.
func TestReconfigureOtherAppAbandoned(t *testing.T) {
	f := newFixture(t)
	l := f.activeLine()
	f.seedHistory(l.BindingID)
	before := f.rows(`SELECT * FROM binding ORDER BY id`) + f.rows(`SELECT * FROM setup_profile ORDER BY id`) + f.rows(`SELECT * FROM chat_state`)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "reconfigure", "id": itoa(l.ID)}})
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_other", "app_secret": newSecret}); err != nil {
		t.Fatal(err)
	}
	v := f.settled()
	if v.Mode != "wizard" || len(v.Stages) != 1 || len(v.Stages[0].Steps) != 2 || v.Stages[0].Steps[1].Key != "lark/code" ||
		!v.Stages[0].Steps[0].CanNext || v.Stages[0].Steps[1].Done {
		t.Fatalf("other app: %+v", v.Stages)
	}
	f.do(ActionRequest{Action: "flow", Value: "back"})
	v = f.settled()
	if v.Mode != "configured" || len(v.Configured.Lines) != 1 || v.Configured.Lines[0].ID != l.ID || v.Configured.Lines[0].State != StateActive {
		t.Fatalf("after going back: %+v", v)
	}
	after := f.rows(`SELECT * FROM binding ORDER BY id`) + f.rows(`SELECT * FROM setup_profile ORDER BY id`) + f.rows(`SELECT * FROM chat_state`)
	if after != before {
		t.Fatalf("changed:\n%s\nwant\n%s", after, before)
	}
}

// TestReconfigureOtherAppReplacesBinding: 「是我」 with another app makes
// the new binding the line (same executor profile) at once; the old
// binding keeps its row, task and chat state but no line; the notification
// chat follows.
func TestReconfigureOtherAppReplacesBinding(t *testing.T) {
	f := newFixture(t)
	l := f.activeLine()
	f.seedHistory(l.BindingID)
	f.do(ActionRequest{Action: "settings", Args: map[string]string{"notify_chat": itoa(l.BindingID)}})
	oldRows := f.rows(`SELECT * FROM binding WHERE id=?`, l.BindingID) + f.rows(`SELECT * FROM chat_state`) + f.rows(`SELECT * FROM task`)
	f.do(ActionRequest{Action: "line", Args: map[string]string{"op": "reconfigure", "id": itoa(l.ID)}})
	if err := f.svc.Credentials(context.Background(), "lark/cred", map[string]string{"app_id": "app_other", "app_secret": newSecret}); err != nil {
		t.Fatal(err)
	}
	f.ch.sendCode()
	f.do(ActionRequest{Action: "check", Step: "lark/code"})
	if s := f.step("lark/code"); s.Done {
		t.Fatal("the bind step is done before 是我 (the channel's line counted as bound)")
	}
	f.do(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	v := f.settled()
	if v.Mode != "configured" || len(v.Configured.Lines) != 1 {
		t.Fatalf("after 是我: %s %+v", v.Mode, v.Configured)
	}
	nl := v.Configured.Lines[0]
	if nl.BindingID == l.BindingID || nl.ProfileID != l.ProfileID || nl.State != StateActive {
		t.Fatalf("new line %+v, old %+v", nl.Line, l)
	}
	var app string
	if err := f.db.QueryRow(`SELECT app_id FROM binding WHERE id=?`, nl.BindingID).Scan(&app); err != nil || app != "app_other" {
		t.Fatalf("new binding app %q %v", app, err)
	}
	if n := f.count(`SELECT COUNT(*) FROM setup_profile WHERE binding_id=?`, l.BindingID); n != 0 {
		t.Fatalf("the old binding still has %d lines", n)
	}
	if got := f.rows(`SELECT * FROM binding WHERE id=?`, l.BindingID) + f.rows(`SELECT * FROM chat_state`) + f.rows(`SELECT * FROM task`); got != oldRows {
		t.Fatalf("old history changed:\n%s\nwant\n%s", got, oldRows)
	}
	if got := f.svc.Settings().NotifyBinding; got != nl.BindingID {
		t.Fatalf("notification chat %d, want the new binding %d", got, nl.BindingID)
	}
	if _, bound, _ := f.ch.state(); len(bound) != 2 || bound[1] != nl.BindingID {
		t.Fatalf("Bound calls %v", bound)
	}
}
