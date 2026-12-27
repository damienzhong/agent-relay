package claude

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

// install writes a synthetic native install of version under home and
// points ~/.local/bin/claude at it, as an update does.
func install(t *testing.T, home, version string) string {
	t.Helper()
	bin := filepath.Join(home, versionsDir, version)
	link := filepath.Join(home, ".local", "bin", "claude")
	for _, d := range []string{filepath.Dir(bin), filepath.Dir(link)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(bin, []byte(fmt.Sprintf("#!/bin/sh\necho '%s (Claude Code)'\n", version)), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.Remove(link)
	if err := os.Symlink(bin, link); err != nil {
		t.Fatal(err)
	}
	return bin
}

func TestResolveFollowsUpdate(t *testing.T) {
	home, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	saved := install(t, home, "2.1.348")
	next := install(t, home, "2.1.357")

	// The saved version stays in use as long as it is there.
	if path, v, err := Resolve(saved, nil); err != nil || path != saved || v != "2.1.348" {
		t.Errorf("saved version there: %s %s %v", path, v, err)
	}
	if err := os.Remove(saved); err != nil {
		t.Fatal(err)
	}
	if path, v, err := Resolve(saved, nil); err != nil || path != next || v != "2.1.357" {
		t.Errorf("saved version deleted: %s %s %v", path, v, err)
	}

	// Without a working link the saved path is reported missing.
	if err := os.Remove(next); err != nil {
		t.Fatal(err)
	}
	if got := Current(saved); got != saved {
		t.Errorf("dangling link: Current = %s", got)
	}
	if _, _, err := Resolve(saved, nil); err == nil {
		t.Error("dangling link: no error")
	}
}

// A CLI installed another way is never swapped for the native install.
func TestCurrentKeepsOtherPaths(t *testing.T) {
	home := t.TempDir()
	install(t, home, "2.1.357")
	for _, p := range []string{filepath.Join(home, "homebrew", "bin", "claude"), filepath.Join(home, ".claude", "local", "claude"), "claude"} {
		if got := Current(p); got != p {
			t.Errorf("Current(%s) = %s", p, got)
		}
	}
}

// Homebrew 升级后旧版本的文件夹没了，用它的链接。
func TestCurrentAfterBrewUpgrade(t *testing.T) {
	prefix := t.TempDir()
	link := filepath.Join(prefix, "bin", "claude")
	os.MkdirAll(filepath.Dir(link), 0o700)
	os.WriteFile(link, nil, 0o700)
	if got := Current(filepath.Join(prefix, "Caskroom", "claude-code", "2.1.348", "claude")); got != link {
		t.Errorf("Current = %q, want %q", got, link)
	}
}
