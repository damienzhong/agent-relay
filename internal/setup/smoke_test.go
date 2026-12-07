package setup

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

func stageKeys(v View, stage string) []string {
	for _, g := range v.Stages {
		if g.ID == stage {
			var out []string
			for _, s := range g.Steps {
				out = append(out, s.Key)
			}
			return out
		}
	}
	return nil
}

// The page smoke test: start the server, trade a ticket for a session,
// load the page and its assets, and walk the whole wizard over HTTP with
// the fake channel and the fake executor until the configured view, then
// use the configured view's settings.
func TestPageSmokeFullFlow(t *testing.T) {
	f := newFixture(t)
	p := newPage(t, f)
	for _, path := range []string{"/setup", "/setup/app.js", "/setup/parts.js", "/setup/cfg.js", "/setup/app.css"} {
		if resp, b := p.do(http.MethodGet, path, nil); resp.StatusCode != http.StatusOK || len(b) == 0 {
			t.Fatalf("%s: %d", path, resp.StatusCode)
		}
	}
	p.open()
	settle := func() View {
		t.Helper()
		for i := 0; i < 100; i++ {
			v, _ := p.state()
			f.wait()
			if !v.Busy {
				v, _ = p.state()
				return v
			}
		}
		t.Fatal("never settled")
		return View{}
	}
	expect := func(want string) View {
		t.Helper()
		v := settle()
		if v.Mode != "wizard" || v.Resume != want {
			t.Fatalf("resume %s (mode %s), want %s", v.Resume, v.Mode, want)
		}
		if v.CSRF == "" {
			t.Fatal("state without the token")
		}
		return v
	}
	must := func(a ActionRequest) {
		t.Helper()
		if e := p.action(a); e != "" {
			t.Fatalf("%+v: %s", a, e)
		}
	}

	v := expect(stepWelcome)
	if got := strings.Join(stageKeys(v, StageWelcome), ","); got != "welcome,w-move,w-bg" {
		t.Fatalf("welcome stage %s", got)
	}
	if len(v.Stages) != 5 || v.Stages[1].Name != "连接聊天工具" || v.Stages[4].Name != "试一下" {
		t.Fatalf("stages %+v", v.Stages)
	}
	must(ActionRequest{Action: "ack", Step: stepWelcome})
	v = expect(stepIM)
	if !findStep(v, stepMove).CanNext || findStep(v, stepMove).Skipped == "" || !findStep(v, stepBG).Done {
		t.Fatal("app already in /Applications and the login item enabled: both should pass")
	}
	must(ActionRequest{Action: "choose", Step: stepIM, Value: "lark"})
	v = expect("lark/cred")
	if got := strings.Join(stageKeys(v, StageChat), ","); got != "im,lark/cred,lark/code" {
		t.Fatalf("chat stage %s", got)
	}
	if resp, b := p.do(http.MethodPost, "/api/credentials", map[string]any{"step": "lark/cred",
		"values": map[string]string{"app_id": "app_synthetic", "app_secret": "sk-synthetic-SECRET-9f3a"}}); resp.StatusCode != http.StatusOK || strings.Contains(string(b), "SECRET") {
		t.Fatalf("credentials: %d", resp.StatusCode)
	}
	expect("lark/code")
	must(ActionRequest{Action: "check", Step: "lark/code"})
	v = expect("lark/code")
	if s := findStep(v, "lark/code"); !v.Waiting || s.Result == nil || !s.Result.Waiting() {
		t.Fatalf("code step should be waiting: %+v", s.Result)
	}
	f.ch.sendCode()
	must(ActionRequest{Action: "check", Step: "lark/code"})
	must(ActionRequest{Action: "act", Step: "lark/code", Value: "yes"})
	expect(stepAI)
	f.login(Kiro, true)
	must(ActionRequest{Action: "check", Step: stepAI})
	if fl := p.f.svc.flow(); fl.Executor != Kiro {
		t.Fatalf("Kiro is the only executor logged in and should be chosen, got %q", fl.Executor)
	}
	v = expect(stepModel)
	if s := findStep(v, stepInstall); s.Skipped == "" || !strings.Contains(s.Skipped, "3.8.2") {
		t.Fatalf("install step: %+v", s)
	}
	must(ActionRequest{Action: "ack", Step: stepModel, Args: map[string]string{"model": "claude-haiku-5.5"}})
	expect(stepPick)
	f.gui.set(func(g *fakeGUI) { g.folder = f.plainFolder("notes") })
	must(ActionRequest{Action: "act", Step: stepPick, Value: "pick"})
	v = expect(stepPick)
	if folder := findStep(v, stepPick).Data.(map[string]any)["folder"]; folder == nil {
		t.Fatal("the picked folder is not shown")
	}
	must(ActionRequest{Action: "act", Step: stepPick, Value: "add", Args: map[string]string{"name": "notes"}})
	v = expect(stepRules)
	if s := findStep(v, stepRules); !s.CanNext || s.Done {
		// The page enables 「授权这个文件夹」 when can_next is set and the box
		// is ticked; the button is what records the acknowledgement.
		t.Fatalf("rules step before the acknowledgement: can_next %v, done %v", s.CanNext, s.Done)
	}
	must(ActionRequest{Action: "ack", Step: stepRules})
	expect(stepRunCheck)
	must(ActionRequest{Action: "check", Step: stepRunCheck})
	v = expect(stepTest)
	if !strings.Contains(string(mustJSON(t, findStep(v, stepTest).Data)), "验通 7KQ2") {
		t.Fatalf("challenge not shown: %+v", findStep(v, stepTest).Data)
	}
	f.ch.phoneVerify(2)
	must(ActionRequest{Action: "check", Step: stepTest})
	v = expect(stepTest)
	items := findStep(v, stepTest).Result.Items
	if items[0].Status != Pass || items[1].Status != Pass || items[2].Status != Waiting {
		t.Fatalf("verification links: %+v", items)
	}
	f.ch.phoneVerify(4)
	must(ActionRequest{Action: "check", Step: stepTest})
	must(ActionRequest{Action: "act", Step: stepTest, Value: "seen"})
	expect(stepDone)
	must(ActionRequest{Action: "act", Step: stepDone, Value: "finish"})

	v = settle()
	if v.Mode != "configured" || v.Configured == nil {
		t.Fatalf("mode %s", v.Mode)
	}
	c := v.Configured
	if len(c.Lines) != 1 || c.Lines[0].State != StateActive || len(c.Workspaces) != 1 || c.Intake != "open" || c.Kiro == nil {
		t.Fatalf("configured view %+v", c)
	}
	must(ActionRequest{Action: "settings", Args: map[string]string{"intake": "paused"}})
	if n := f.count(`SELECT COUNT(*) FROM intake_state WHERE state='paused' AND source='setup'`); n != 1 {
		t.Fatal("the intake switch did not write intake_state")
	}
	must(ActionRequest{Action: "settings", Args: map[string]string{"ide_push": "1", "daily_status": "1", "lark_menu": "0"}})
	if s := f.svc.Settings(); !s.IDEPush || !s.DailyStatus || s.LarkMenu {
		t.Fatalf("features %+v", s)
	}
	must(ActionRequest{Action: "settings", Args: map[string]string{"profile": itoa(c.Kiro.Profile), "model": "", "effort": "max"}})
	if v = settle(); v.Configured.Kiro.Effort != "max" || v.Configured.Kiro.Model != "" {
		t.Fatalf("kiro settings %+v", v.Configured.Kiro)
	}
	must(ActionRequest{Action: "workspace", Args: map[string]string{"op": "rename", "id": itoa(c.Workspaces[0].ID), "name": "archive"}})
	if e := p.action(ActionRequest{Action: "settings", Args: map[string]string{"notify_chat": "999"}}); e == "" {
		t.Fatal("a notification chat that is not a line must be refused")
	}
	must(ActionRequest{Action: "settings", Args: map[string]string{"notify_chat": itoa(c.Lines[0].BindingID)}})
	v, raw := p.state()
	if v.Configured.Workspaces[0].Name != "archive" || v.Configured.Intake != "paused" || v.Configured.NotifyChat != c.Lines[0].BindingID {
		t.Fatalf("after the settings: %+v", v.Configured)
	}
	if strings.Contains(string(raw), "sk-synthetic-SECRET") {
		t.Fatal("the configured view has the secret")
	}
	must(ActionRequest{Action: "workspace", Args: map[string]string{"op": "remove", "id": itoa(c.Workspaces[0].ID)}})
	if v, _ = p.state(); len(v.Configured.Workspaces) != 0 {
		t.Fatalf("workspaces after remove: %+v", v.Configured.Workspaces)
	}
}

func mustJSON(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
