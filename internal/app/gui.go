package app

import (
	"context"
	"encoding/json"
	"errors"
	"os/exec"
	"syscall"

	"agentrelay/internal/control"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/setup"
)

// guiBridge is setup.GUI over the GUI process (control.GUIQueue): the
// background has no GUI session, so the panels, the move, notifications
// and the login item go to AgentRelayApp (design「macOS 分发及启动」).
type guiBridge struct{ q *control.GUIQueue }

// errNoExecutablePanel: the GUI process has no file panel for an
// executable yet (control has no such kind); the owner types the path.
var errNoExecutablePanel = errors.New("这个版本的窗口进程还不能选择可执行文件，请把 CLI 装在官方位置或 PATH 里")

func (g *guiBridge) submit(ctx context.Context, kind string, params, out any) error {
	raw, err := g.q.Submit(ctx, kind, params)
	if err != nil {
		var ge *control.GUIError
		if errors.As(err, &ge) && ge.Code == control.GUICancelled {
			return setup.ErrCancelled
		}
		return err
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, out)
}

func (g *guiBridge) AppStatus(ctx context.Context) (setup.AppStatus, error) {
	var r control.AppLocationResult
	if err := g.submit(ctx, control.GUIAppLocation, nil, &r); err != nil {
		return setup.AppStatus{}, err
	}
	return setup.AppStatus{Path: r.Path, InApplications: r.Recommended, Translocated: r.Translocated,
		Admin: syscall.Access("/Applications", 2) == nil}, nil
}

func (g *guiBridge) MoveApp(ctx context.Context) (setup.MoveResult, error) {
	var r control.MoveAppResult
	err := g.submit(ctx, control.GUIMoveApp, nil, &r)
	var ge *control.GUIError
	switch {
	case errors.As(err, &ge) && ge.Code == control.GUITargetExists:
		return setup.MoveResult{Code: "target_exists", Dest: ge.Message}, nil
	case err != nil:
		return setup.MoveResult{}, err
	}
	return setup.MoveResult{Moved: true, Dest: r.Path, Relaunched: true}, nil
}

func (g *guiBridge) LoginItem(ctx context.Context) (setup.LoginItemState, error) {
	var r control.LoginItemResult
	if err := g.submit(ctx, control.GUILoginItem, control.LoginItemParams{Action: "status"}, &r); err != nil {
		return "", err
	}
	return setup.LoginItemState(r.Status), nil
}

// settingsURLs are the System Settings panes the page points at.
var settingsURLs = map[setup.SettingsPane]string{
	setup.PaneLoginItems:      "x-apple.systempreferences:com.apple.LoginItems-Settings.extension",
	setup.PaneFilesAndFolders: "x-apple.systempreferences:com.apple.preference.security?Privacy_FilesAndFolders",
	setup.PaneNotifications:   "x-apple.systempreferences:com.apple.Notifications-Settings.extension",
}

// OpenSettings opens the pane with /usr/bin/open: a LaunchAgent runs in
// the owner's GUI session, so the GUI process is not needed for it.
func (g *guiBridge) OpenSettings(ctx context.Context, pane setup.SettingsPane) error {
	u, ok := settingsURLs[pane]
	if !ok {
		return errors.New("app: unknown settings pane")
	}
	return exec.CommandContext(ctx, "/usr/bin/open", u).Run()
}

func (g *guiBridge) PickFolder(ctx context.Context) (string, error) {
	var r control.PickFolderResult
	if err := g.submit(ctx, control.GUIPickFolder, control.PickFolderParams{Prompt: "选一个让 AgentRelay 工作的文件夹"}, &r); err != nil {
		return "", err
	}
	return r.Path, nil
}

func (g *guiBridge) PickExecutable(context.Context) (string, error) { return "", errNoExecutablePanel }

// Screenshot is setup.Screenshotter: the owner drags a box, the picture
// goes to path.
func (g *guiBridge) Screenshot(ctx context.Context, path string) error {
	var r control.ScreenshotResult
	return g.submit(ctx, control.GUIScreenshot, control.ScreenshotParams{Path: path}, &r)
}

func (g *guiBridge) RequestNotifications(ctx context.Context) (bool, error) {
	var r control.NotificationPermissionResult
	if err := g.submit(ctx, control.GUINotificationPermission, nil, &r); err != nil {
		return false, err
	}
	return r.Granted, nil
}

func (g *guiBridge) Notify(ctx context.Context, n setup.Notification) error {
	var r control.NotifyResult
	return g.submit(ctx, control.GUINotify, control.NotifyParams{Title: n.Title, Body: n.Body}, &r)
}

// hookFiles is setup.HookFiles over idesessions.Hooks.
type hookFiles struct{ h idesessions.Hooks }

func hookViews(ps []idesessions.HookPlan) []setup.HookFile {
	out := make([]setup.HookFile, 0, len(ps))
	for _, p := range ps {
		out = append(out, setup.HookFile{FolderID: p.FolderID, Workspace: p.Workspace, File: p.File, Exclude: p.Exclude, State: p.State})
	}
	return out
}

func (h hookFiles) Plan(ctx context.Context, ids ...int64) ([]setup.HookFile, error) {
	ps, err := h.h.Plan(ctx, ids...)
	return hookViews(ps), err
}

func (h hookFiles) Write(ctx context.Context, ids ...int64) ([]setup.HookFile, error) {
	ps, err := h.h.Write(ctx, ids...)
	return hookViews(ps), err
}

func (h hookFiles) Remove(ctx context.Context, ids ...int64) error { return h.h.Remove(ctx, ids...) }
