package setup

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"testing"
)

// 「/ws 项目名」 for a project not added yet: a full path is added as a
// workspace; then a name next to a workspace folder is found and added;
// an existing one is returned as it is; a name nobody has, or the home
// folder, says why in words.
func TestFolderForChat(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	app := f.plainFolder("projects/app")
	f.plainFolder("projects/lib")
	id, err := f.svc.FolderForChat(ctx, Kiro, app)
	if err != nil || id == 0 {
		t.Fatalf("by path: %d %v", id, err)
	}
	lib, err := f.svc.FolderForChat(ctx, Kiro, "LIB")
	if err != nil || lib == 0 || lib == id {
		t.Fatalf("by name: %d %v", lib, err)
	}
	ws, _ := f.svc.Workspaces(ctx, Kiro)
	if len(ws) != 2 || ws[1].Folders[0].Path != filepath.Join(f.root, "projects", "lib") {
		t.Fatalf("workspaces %+v", ws)
	}
	if again, err := f.svc.FolderForChat(ctx, Kiro, "lib"); err != nil || again != lib {
		t.Fatalf("again: %d %v", again, err)
	}
	var we ErrWorkspace
	if _, err := f.svc.FolderForChat(ctx, Kiro, "nothing-here"); !errors.As(err, &we) || !strings.Contains(we.Owner(), "没找到叫「nothing-here」的项目") {
		t.Fatalf("unknown name: %v", err)
	}
	if _, err := f.svc.FolderForChat(ctx, Kiro, f.home); !errors.As(err, &we) || !strings.Contains(we.Owner(), "整个主目录") {
		t.Fatalf("home: %v", err)
	}
}
