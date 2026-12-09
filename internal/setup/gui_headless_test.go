package setup

import (
	"context"
	"errors"
	"testing"
)

// Script mode has no window process: folders are typed in (the setup page
// says so), and the login item is the LaunchAgent definition.
func TestHeadlessLoginItemStates(t *testing.T) {
	ctx := context.Background()
	for _, c := range []struct {
		name    string
		written bool
		loaded  bool
		want    LoginItemState
	}{
		{"not written", false, false, LoginItemNotRegistered},
		{"written, not loaded", true, false, LoginItemRequiresApproval},
		{"written and loaded", true, true, LoginItemEnabled},
	} {
		g := HeadlessGUI{PlistWritten: func() bool { return c.written }, Loaded: func(context.Context) bool { return c.loaded }}
		if got, err := g.LoginItem(ctx); err != nil || got != c.want {
			t.Errorf("%s: %v %v, want %v", c.name, got, err, c.want)
		}
	}
}

// Notification text goes into an AppleScript string: quotes and backslashes
// are escaped and line breaks become spaces.
func TestAppleScriptTextQuotes(t *testing.T) {
	if got := appleScriptText("a\"b\\c\nd"); got != `a\"b\\c d` {
		t.Errorf("appleScriptText = %q", got)
	}
}

// Without a window the folder button refuses a relative path, and the setup
// page is told to take the full path typed in.
func TestPathFolderNeedsAFullPath(t *testing.T) {
	f := newFixture(t, func(f *fixture) { f.cfg.GUI = HeadlessGUI{} })
	err := f.svc.Do(context.Background(), ActionRequest{Action: "workspace",
		Args: map[string]string{"op": "path", "executor": "kiro", "path": "relative/folder"}})
	var we ErrWorkspace
	if !errors.As(err, &we) {
		t.Fatalf("a relative path: %v, want a refusal", err)
	}
}

// A typed full path is analysed like a picked folder and can be added.
func TestPathFolderTakesTheTypedFolder(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t, func(f *fixture) { f.cfg.GUI = HeadlessGUI{} })
	folder := f.plainFolder("typed-notes")
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "path", "executor": Kiro, "path": folder}})
	f.settled()
	f.do(ActionRequest{Action: "workspace", Args: map[string]string{"op": "add", "name": "typed-notes"}})
	ws, _ := f.svc.Workspaces(ctx, Kiro)
	if len(ws) != 1 {
		t.Fatalf("workspaces after the typed path: %+v", ws)
	}
}
