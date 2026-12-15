package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/app"
	"agentrelay/internal/launchd"
	"agentrelay/internal/store"
	"agentrelay/internal/wt"
)

// fakeApp makes an AgentRelay.app at dir with version v in its Info.plist.
func fakeApp(t *testing.T, dir, v string) string {
	t.Helper()
	p := filepath.Join(dir, "AgentRelay.app")
	os.MkdirAll(filepath.Join(p, "Contents", "MacOS"), 0o755)
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>
	<key>AgentRelayVersion</key>
	<string>` + v + `</string></dict></plist>`
	if err := os.WriteFile(filepath.Join(p, "Contents", "Info.plist"), []byte(plist), 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

// install-survey: the apps in both 「应用程序」 and the one the LaunchAgent
// starts, without the one being installed (--exclude); what the data
// directory's configuration has, from a database read without migrating
// it; JSON for the app. install-reset moves the data directory aside.
func TestInstallSurveyAndReset(t *testing.T) {
	h := newHarness(t)
	home, system := t.TempDir(), t.TempDir()
	h.c.getenv = func(k string) string {
		switch k {
		case app.EnvDataDir:
			return h.dir
		case "HOME":
			return home
		case "AGENTRELAY_SYSTEM_APPS":
			return system
		}
		return ""
	}
	fakeApp(t, system, "54316e3")
	downloads := fakeApp(t, filepath.Join(home, "Downloads", "old"), "2e419c0")
	incoming := fakeApp(t, filepath.Join(home, "Downloads", "new"), "56a85cd")
	plist := launchd.PlistPath(home)
	os.MkdirAll(filepath.Dir(plist), 0o755)
	os.WriteFile(plist, []byte(`<plist><dict><key>ProgramArguments</key><array><string>`+downloads+`/Contents/MacOS/agentrelay</string><string>serve</string></array></dict></plist>`), 0o644)

	// No configuration yet (a folder an install made is none).
	os.MkdirAll(filepath.Join(h.dir, "bin"), 0o700)
	if code := h.c.run("install-survey", []string{"--exclude", incoming}); code != 0 {
		t.Fatalf("survey: %d %s", code, h.err.String())
	}
	if out := h.out.String(); !strings.Contains(out, "已装的 AgentRelay："+system+"/AgentRelay.app（版本 54316e3）") ||
		!strings.Contains(out, downloads+"（版本 2e419c0）") || strings.Contains(out, "56a85cd") || strings.Contains(out, "现在的配置") {
		t.Fatalf("survey without data:\n%s", out)
	}

	os.MkdirAll(h.dir, 0o700)
	db, err := store.Open(app.DatabasePath(h.dir))
	if err != nil {
		t.Fatal(err)
	}
	ms := time.Date(2026, 12, 15, 14, 30, 0, 0, time.Local).UnixMilli()
	for _, q := range []string{
		`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, created_at) VALUES (1, 'lark', 'intl', 'cli_a1b2', 'k', 'u', 0)`,
		`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, updated_at) VALUES (1, 'kiro', '/k', 'v', '/h', 0)`,
		`INSERT INTO workspace (id, executor, name, real_path, detected_kind, kind, copy_root, added_at) VALUES
			(1, 'kiro', 'huiying', '', 'plain', 'plain', '', 0), (2, 'kiro', 'notes', '', 'plain', 'plain', '', 0),
			(3, 'kiro', 'draft', '', 'plain', 'plain', '', 0), (4, 'kiro', 'relay', '', 'plain', 'plain', '', 0)`,
		`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
			VALUES (1, 1, 'lark', 1, 1, 'kiro', 1, 1, 'message', ?, 0)`,
	} {
		if _, err := db.Exec(q, ms); err != nil {
			t.Fatalf("%s: %v", q, err)
		}
	}
	db.Close()
	b, _ := json.Marshal(wt.Config{Sites: []wt.Site{{ID: "a"}, {ID: "b"}}, Accounts: []wt.Account{{ID: "me"}}})
	os.WriteFile(filepath.Join(h.dir, wt.ConfigFile), b, 0o600)

	h.out.Reset()
	if code := h.c.run("install-survey", []string{"--json", "--exclude", incoming}); code != 0 {
		t.Fatalf("survey: %d %s", code, h.err.String())
	}
	var s survey
	if err := json.Unmarshal([]byte(h.out.String()), &s); err != nil {
		t.Fatalf("%v: %s", err, h.out.String())
	}
	want := []string{"聊天工具：Lark（应用 cli_a1b2）", "AI 助手：Kiro", "工作区：4 个（huiying、notes、draft 等）", "任务：做过 1 件，最近一次 2026-12-15 14:30",
		"工作站点：2 个站点、1 个账号"}
	if len(s.Apps) != 2 || !s.Data.Exists || strings.Join(s.Data.Lines, "|") != strings.Join(want, "|") || s.Background.Running {
		t.Fatalf("survey %+v", s)
	}
	if !strings.Contains(s.Text, "现在的配置（"+h.dir+"）：\n  聊天工具：Lark（应用 cli_a1b2）\n") {
		t.Fatalf("text %q", s.Text)
	}

	h.out.Reset()
	if code := h.c.run("install-reset", nil); code != 0 {
		t.Fatalf("reset: %d %s", code, h.err.String())
	}
	dest := strings.TrimSpace(h.out.String())
	if !strings.HasPrefix(filepath.Base(dest), filepath.Base(h.dir)+"-旧配置-") || filepath.Dir(dest) != filepath.Dir(h.dir) {
		t.Fatalf("moved to %q", dest)
	}
	if _, err := os.Stat(h.dir); !os.IsNotExist(err) {
		t.Fatal("the data directory stayed")
	}
	if _, err := os.Stat(filepath.Join(dest, wt.ConfigFile)); err != nil {
		t.Fatal(err)
	}
	h.out.Reset()
	if code := h.c.run("install-reset", nil); code != 0 || !strings.Contains(h.out.String(), "没有以前的配置") {
		t.Fatalf("reset again: %d %q", code, h.out.String())
	}
	if got := backupDir(h.dir, time.Now()); got == dest {
		t.Fatal("backup name reused")
	}
}

// install-reset refuses while the background runs.
func TestInstallResetWhileRunning(t *testing.T) {
	h := newHarness(t)
	ready := make(chan struct{})
	h.daemon(t, app.Options{Ready: func() { close(ready) }})
	<-ready
	if code := h.c.run("install-reset", nil); code != 1 || !strings.Contains(h.err.String(), "后台还在运行") {
		t.Fatalf("while running: %d %q", code, h.err.String())
	}
	if _, err := os.Stat(h.dir); err != nil {
		t.Fatal("moved while running")
	}
}
