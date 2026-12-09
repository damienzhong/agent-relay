package setup

import (
	"context"
	"os/exec"
	"strings"
)

// HeadlessGUI is the GUI of an install without AgentRelay.app (script mode,
// scripts/install-cli.sh): there is no window process. Folders are typed in
// the setup page, notifications go out with osascript, and the login item is
// the LaunchAgent definition the script wrote. Nothing here moves an app or
// opens a System Settings pane.
type HeadlessGUI struct {
	// PlistWritten reports whether the LaunchAgent definition exists.
	PlistWritten func() bool
	// Loaded reports whether launchd has the LaunchAgent loaded.
	Loaded func(ctx context.Context) bool
}

// Headless is true for the script-mode GUI; the setup page then takes folder
// paths typed in, not from a window.
func (HeadlessGUI) Headless() bool { return true }

func (HeadlessGUI) AppStatus(context.Context) (AppStatus, error) {
	return AppStatus{}, ErrWorkspace{"脚本模式没有 AgentRelay.app，没有要移动的应用"}
}

func (HeadlessGUI) MoveApp(context.Context) (MoveResult, error) {
	return MoveResult{}, ErrWorkspace{"脚本模式没有 AgentRelay.app，不用移动"}
}

func (g HeadlessGUI) LoginItem(ctx context.Context) (LoginItemState, error) {
	if g.PlistWritten == nil || !g.PlistWritten() {
		return LoginItemNotRegistered, nil
	}
	if g.Loaded != nil && g.Loaded(ctx) {
		return LoginItemEnabled, nil
	}
	return LoginItemRequiresApproval, nil
}

func (HeadlessGUI) OpenSettings(context.Context, SettingsPane) error {
	return ErrWorkspace{"脚本模式不打开系统设置；需要的话按引导页的提示手动处理"}
}

func (HeadlessGUI) PickFolder(context.Context) (string, error) {
	return "", ErrWorkspace{"脚本模式没有选择窗口，请直接输入文件夹的完整路径"}
}

func (HeadlessGUI) PickExecutable(context.Context) (string, error) {
	return "", ErrWorkspace{"脚本模式没有选择窗口，请直接输入程序的完整路径"}
}

func (HeadlessGUI) RequestNotifications(context.Context) (bool, error) {
	return false, ErrWorkspace{"脚本模式没有系统通知权限；结果和提醒仍然发到 Lark"}
}

// Notify posts a notification through Notification Center (osascript).
func (HeadlessGUI) Notify(ctx context.Context, n Notification) error {
	script := `display notification "` + appleScriptText(n.Body) + `" with title "` + appleScriptText(n.Title) + `"`
	return exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script).Run()
}

// appleScriptText quotes text for a double-quoted AppleScript string.
func appleScriptText(s string) string {
	return strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\n", " ", "\r", " ").Replace(s)
}

// headless reports whether the GUI is the script-mode one.
func (s *Service) headless() bool {
	h, ok := s.cfg.GUI.(interface{ Headless() bool })
	return ok && h.Headless()
}
