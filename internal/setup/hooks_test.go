package setup

import (
	"context"
	"errors"
	"sync"
	"testing"
)

// fakeHooks stands in for idesessions.Hooks.
type fakeHooks struct {
	mu      sync.Mutex
	plan    []HookFile
	written [][]int64
	removed [][]int64
}

func (h *fakeHooks) Plan(context.Context, ...int64) ([]HookFile, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]HookFile(nil), h.plan...), nil
}

func (h *fakeHooks) Write(_ context.Context, ids ...int64) ([]HookFile, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.written = append(h.written, ids)
	return nil, nil
}

func (h *fakeHooks) Remove(_ context.Context, ids ...int64) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.removed = append(h.removed, ids)
	return nil
}

// TestIDEPushWritesHookFilesOnlyAfterConfirmation: design「IDE 完成推送」
// 开启前引导页列出要写的每个文件夹和文件，本人确认后才写. The configured view
// lists the files; turning the push on without the confirmation writes
// nothing and leaves it off; with it, every listed folder except a
// conflicting one is written and the push is on; 关闭 removes the files;
// removing a workspace removes its file.
func TestIDEPushWritesHookFilesOnlyAfterConfirmation(t *testing.T) {
	hooks := &fakeHooks{plan: []HookFile{
		{WorkspaceID: 1, Workspace: "repo", File: "/w/repo/.kiro/hooks/agentrelay-ide-done.json", Exclude: "/w/repo/.git/info/exclude", State: HookNew},
		{WorkspaceID: 2, Workspace: "notes", File: "/w/notes/.kiro/hooks/agentrelay-ide-done.json", State: HookConflict},
	}}
	f := newFixture(t, func(f *fixture) { f.cfg.Hooks = hooks })
	ctx := context.Background()

	c, err := f.svc.configured(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Hooks) != 2 || c.Hooks[0].File != hooks.plan[0].File {
		t.Fatalf("configured view hooks %+v, want the plan", c.Hooks)
	}
	err = f.svc.Do(ctx, ActionRequest{Action: "settings", Args: map[string]string{"ide_push": "1"}})
	var we ErrWorkspace
	if !errors.As(err, &we) {
		t.Fatalf("ide_push without confirmation: %v, want a refusal", err)
	}
	if f.svc.Settings().IDEPush || len(hooks.written) != 0 {
		t.Fatalf("push %v, written %v after a refusal", f.svc.Settings().IDEPush, hooks.written)
	}
	f.do(ActionRequest{Action: "settings", Args: map[string]string{"ide_push": "1", "confirm_hooks": "1"}})
	if !f.svc.Settings().IDEPush || len(hooks.written) != 1 || len(hooks.written[0]) != 1 || hooks.written[0][0] != 1 {
		t.Fatalf("push %v, written %v, want on and only workspace 1", f.svc.Settings().IDEPush, hooks.written)
	}
	f.do(ActionRequest{Action: "settings", Args: map[string]string{"ide_push": "0"}})
	if f.svc.Settings().IDEPush || len(hooks.removed) != 1 || len(hooks.removed[0]) != 0 {
		t.Fatalf("push %v, removed %v, want off and every file removed", f.svc.Settings().IDEPush, hooks.removed)
	}
	if _, err := f.db.Exec(`INSERT INTO workspace (id, name, real_path, detected_kind, kind, copy_root, added_at)
		VALUES (7, 'gone', '/w/gone', 'plain', 'plain', '/w', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.RemoveWorkspace(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if len(hooks.removed) != 2 || len(hooks.removed[1]) != 1 || hooks.removed[1][0] != 7 {
		t.Fatalf("removed %v after removing workspace 7", hooks.removed)
	}
}
