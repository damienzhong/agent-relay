package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func putFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func fakeApp(t *testing.T, dir, name, id string) {
	t.Helper()
	plist := `<?xml version="1.0" encoding="UTF-8"?><plist version="1.0"><dict>`
	if id != "" {
		plist += "<key>CFBundleIdentifier</key>\n\t<string>" + id + "</string>"
	}
	putFile(t, filepath.Join(dir, name, "Contents", "Info.plist"), plist+"</dict></plist>")
}

// The chat apps are found by bundle ID, or by name when the plist is
// binary; the default channel is Lark whenever Lark is there, DingTalk
// when only it is, none for only Feishu or nothing.
func TestDetectIMAndDefaultChannel(t *testing.T) {
	cases := []struct {
		name  string
		apps  func(dir string)
		want  IMApps
		deflt string
	}{
		{"lark", func(d string) { fakeApp(t, d, "LarkSuite.app", "com.larksuite.larkApp") }, IMApps{Lark: true}, "lark"},
		{"lark and dingtalk", func(d string) {
			fakeApp(t, d, "LarkSuite.app", "com.larksuite.larkApp")
			putFile(t, filepath.Join(d, "DingTalk.app", "Contents", "Info.plist"), "bplist00...")
		}, IMApps{Lark: true, DingTalk: true}, "lark"},
		{"only feishu", func(d string) { fakeApp(t, d, "飞书.app", "") }, IMApps{Feishu: true}, ""},
		{"only dingtalk", func(d string) { fakeApp(t, d, "钉钉.app", "com.alibaba.DingTalkMac") }, IMApps{DingTalk: true}, "dingtalk"},
		{"none", func(d string) { fakeApp(t, d, "Lark.app", "com.example.notlark") }, IMApps{}, ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			c.apps(dir)
			got := detectIMIn([]string{dir, filepath.Join(dir, "missing")})
			if got != c.want || got.defaultChannel() != c.deflt {
				t.Fatalf("got %+v default %q, want %+v %q", got, got.defaultChannel(), c.want, c.deflt)
			}
		})
	}
}

// The recent folders come from the four places, newest first; folders that
// are gone, temporary, the home itself or in the data directory are left
// out, and a file that does not parse is skipped.
func TestRecentFolders(t *testing.T) {
	home := t.TempDir()
	data := filepath.Join(home, "Library", "Application Support", "AgentRelay")
	tmp := filepath.Join(home, "tmp")
	mk := func(name string) string {
		p := filepath.Join(home, name)
		if err := os.MkdirAll(p, 0o755); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ide, cli, sess, old, inData, inTmp := mk("Projects/ide-app"), mk("Projects/cli-tool"), mk("Docs/notes"), mk("Projects/old"), mk("Library/Application Support/AgentRelay/x"), mk("tmp/scratch")
	kiro := filepath.Join(home, "Library", "Application Support", "Kiro", "User")
	now := time.Now()
	ws := filepath.Join(kiro, "workspaceStorage")
	putFile(t, filepath.Join(ws, "a", "workspace.json"), `{"folder": "file://`+ide+`"}`)
	putFile(t, filepath.Join(ws, "a", "state.vscdb"), "x")
	_ = os.Chtimes(filepath.Join(ws, "a", "state.vscdb"), now.Add(-time.Hour), now.Add(-time.Hour))
	putFile(t, filepath.Join(ws, "b", "workspace.json"), `{"folder": "file://`+old+`"}`)
	putFile(t, filepath.Join(ws, "b", "state.vscdb"), "x")
	_ = os.Chtimes(filepath.Join(ws, "b", "state.vscdb"), now.Add(-72*time.Hour), now.Add(-72*time.Hour))
	putFile(t, filepath.Join(ws, "c", "workspace.json"), `{"folder": "file://`+filepath.Join(home, "gone")+`"}`)
	putFile(t, filepath.Join(ws, "d", "workspace.json"), `not json`)
	putFile(t, filepath.Join(kiro, "globalStorage", "storage.json"), `{"backupWorkspaces":{"folders":[{"folderUri":"file://`+inData+`"}]},"windowsState":{"lastActiveWindow":{"folder":"file://`+home+`"}}}`)
	_ = os.Chtimes(filepath.Join(kiro, "globalStorage", "storage.json"), now.Add(-200*time.Hour), now.Add(-200*time.Hour))
	sessions := filepath.Join(home, ".kiro", "sessions")
	putFile(t, filepath.Join(sessions, "h1", "sess_1", "session.json"), `{"rootPaths":["`+sess+`"],"lastModifiedAt":"`+now.Add(-10*time.Minute).UTC().Format(time.RFC3339Nano)+`"}`)
	putFile(t, filepath.Join(sessions, "h2", "sess_2", "session.json"), `{"rootPaths":["`+inTmp+`"],"lastModifiedAt":"`+now.UTC().Format(time.RFC3339Nano)+`"}`)
	putFile(t, filepath.Join(sessions, "_global", "sess_3", "session.json"), `{"rootPaths":null}`)
	putFile(t, filepath.Join(sessions, "cli", "x.json"), `{"cwd":"`+cli+`","updated_at":"`+now.Add(-30*time.Minute).UTC().Format(time.RFC3339Nano)+`"}`)
	got := RecentFolders(home, data, tmp)
	var names []string
	for _, r := range got {
		names = append(names, r.Name+"/"+r.Source)
	}
	if want := "notes/ide cli-tool/cli ide-app/ide old/ide"; strings.Join(names, " ") != want {
		t.Fatalf("recent = %v, want %s", names, want)
	}
	if got[0].At == 0 || got[0].At < got[1].At {
		t.Fatalf("times: %+v", got)
	}
	if r := RecentFolders(t.TempDir(), data, tmp); len(r) != 0 {
		t.Fatalf("nothing recorded: %+v", r)
	}
}

// Only LARK_APP_ID is taken from the old bridge's file: the secret line is
// not returned.
func TestOldBridgeApp(t *testing.T) {
	home := t.TempDir()
	if got := OldBridgeApp(home); got != "" {
		t.Fatalf("no file: %q", got)
	}
	putFile(t, filepath.Join(home, ".kiro", "lark-bot.env"), "LARK_APP_SECRET='s3cr3t-value'\nOWNER_OPEN_ID=ou_x\nLARK_APP_ID='cli_a1b2c3d4'\n")
	if got := OldBridgeApp(home); got != "cli_a1b2c3d4" {
		t.Fatalf("app = %q", got)
	}
	putFile(t, filepath.Join(home, ".kiro", "lark-bot.env"), "LARK_APP_SECRET=s3cr3t\n")
	if got := OldBridgeApp(home); got != "" {
		t.Fatalf("no app line: %q", got)
	}
}

// The earlier bridge runs when a python process runs lark-kiro-bridge.py;
// the stop command is its LaunchAgent's bootout when the plist is found,
// else kill with the process IDs. An editor on the script does not count.
func TestOldBridgeRunning(t *testing.T) {
	home := t.TempDir()
	ps := ""
	old := psOutput
	psOutput = func(context.Context) ([]byte, error) { return []byte(ps), nil }
	t.Cleanup(func() { psOutput = old })
	ps = "  101 /usr/bin/vim /Users/x/.kiro/bin/lark-kiro-bridge.py\n  102 /bin/zsh -l\n"
	if p, err := OldBridgeRunning(context.Background(), home); err != nil || p.Running {
		t.Fatalf("not running: %+v %v", p, err)
	}
	ps += "  4242 /usr/bin/python3 -u /Users/x/.kiro/bin/lark-kiro-bridge.py\n"
	if p, err := OldBridgeRunning(context.Background(), home); err != nil || !p.Running || p.Stop != "kill 4242" {
		t.Fatalf("running, no agent: %+v %v", p, err)
	}
	putFile(t, filepath.Join(home, "Library", "LaunchAgents", "com.example.other.plist"), "<plist>other</plist>")
	putFile(t, filepath.Join(home, "Library", "LaunchAgents", "com.example.lark-kiro-bridge.plist"),
		"<plist><string>/usr/bin/python3</string><string>/Users/x/.kiro/bin/lark-kiro-bridge.py</string></plist>")
	want := "launchctl bootout gui/" + strconv.Itoa(os.Getuid()) + "/com.example.lark-kiro-bridge"
	if p, _ := OldBridgeRunning(context.Background(), home); p.Stop != want {
		t.Fatalf("stop %q, want %q", p.Stop, want)
	}
	psOutput = func(context.Context) ([]byte, error) { return nil, errors.New("ps failed") }
	if _, err := OldBridgeRunning(context.Background(), home); err == nil {
		t.Fatal("ps failed without an error")
	}
}
