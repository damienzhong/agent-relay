package ops

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"agentrelay/internal/task"
)

func script(t *testing.T, path, body string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// Prober over synthetic CLIs: present and verified, removed, not
// executable, another version; the link the profile records is followed.
func TestProberExecutors(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	p := Prober{Home: dir}
	kiroCLI := filepath.Join(dir, "kiro", "kiro-cli")
	script(t, kiroCLI, `echo "kiro-cli 3.8.2"`)
	link := filepath.Join(dir, "bin", "kiro-cli")
	os.MkdirAll(filepath.Dir(link), 0o755)
	if err := os.Symlink(kiroCLI, link); err != nil {
		t.Fatal(err)
	}
	codexCLI := filepath.Join(dir, "codex")
	script(t, codexCLI, `echo "codex-cli 0.174.0"`)

	cases := []struct {
		name  string
		setup func()
		exec  task.Executor
		path  string
		want  string
	}{
		{"kiro ok", func() {}, task.Kiro, link, ""},
		{"codex ok", func() {}, task.Codex, codexCLI, ""},
		{"kiro other version", func() { script(t, kiroCLI, `echo "kiro-cli 3.7.0"`) }, task.Kiro, link, "版本 3.7.0 不在已验证的版本里"},
		{"kiro no version", func() { script(t, kiroCLI, `exit 3`) }, task.Kiro, link, ProblemNoVersion},
		{"kiro not executable", func() { os.Chmod(kiroCLI, 0o644) }, task.Kiro, link, ProblemNotExecutable},
		{"kiro removed (quarantined)", func() { os.Remove(kiroCLI) }, task.Kiro, link, ProblemMissing},
		{"codex newer version", func() { script(t, codexCLI, `echo "codex-cli 0.180.0-alpha.5"`) }, task.Codex, codexCLI, ""},
		{"codex older version", func() { script(t, codexCLI, `echo "codex-cli 0.173.0"`) }, task.Codex, codexCLI, "版本 0.173.0 不在已验证的版本里"},
		{"codex is a directory", func() { os.Remove(codexCLI); os.Mkdir(codexCLI, 0o755) }, task.Codex, codexCLI, ProblemMissing},
	}
	for _, c := range cases {
		c.setup()
		if got := p.Executor(ctx, c.exec, c.path, filepath.Join(dir, "kiro-home")); got != c.want {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
}

// Claude Code updates itself and deletes old versions: a profile's deleted
// version is checked through the installer's link, so the line goes on; an
// update out of the accepted range is still reported.
func TestProberClaudeUpdate(t *testing.T) {
	home := t.TempDir()
	versions := filepath.Join(home, ".local", "share", "claude", "versions")
	link := filepath.Join(home, ".local", "bin", "claude")
	os.MkdirAll(filepath.Dir(link), 0o755)
	update := func(version string) {
		script(t, filepath.Join(versions, version), `echo "`+version+` (Claude Code)"`)
		os.Remove(link)
		if err := os.Symlink(filepath.Join(versions, version), link); err != nil {
			t.Fatal(err)
		}
	}
	saved := filepath.Join(versions, "2.1.348") // already deleted
	for _, c := range []struct{ version, want string }{
		{"2.1.357", ""},
		{"2.2.0", "版本 2.2.0 不在已验证的版本里"},
	} {
		update(c.version)
		if got := (Prober{Home: home}).Executor(context.Background(), task.Claude, saved, ""); got != c.want {
			t.Errorf("updated to %s: %q, want %q", c.version, got, c.want)
		}
	}
	os.Remove(link)
	if got := (Prober{Home: home}).Executor(context.Background(), task.Claude, saved, ""); got != ProblemMissing {
		t.Errorf("no link: %q", got)
	}
}

// The KIRO_HOME of the profile reaches the version check.
func TestProberKiroHome(t *testing.T) {
	dir := t.TempDir()
	cli := filepath.Join(dir, "kiro-cli")
	script(t, cli, `[ "$KIRO_HOME" = "`+dir+`/home" ] && echo "kiro-cli 3.8.2"`)
	if got := (Prober{}).Executor(context.Background(), task.Kiro, cli, filepath.Join(dir, "home")); got != "" {
		t.Fatalf("with the profile's KIRO_HOME: %q", got)
	}
}

// git: /usr/bin/git only with xcode-select naming an existing directory
// (never run /usr/bin/git itself); another git must be executable.
func TestProberGit(t *testing.T) {
	dir := t.TempDir()
	ctx := context.Background()
	dev := filepath.Join(dir, "CommandLineTools")
	os.Mkdir(dev, 0o755)
	xs := filepath.Join(dir, "xcode-select")
	script(t, xs, `echo "`+dev+`"`)
	if got := (Prober{XcodeSelect: xs}).Git(ctx); got != "" {
		t.Fatalf("with developer tools: %q", got)
	}
	os.Remove(dev)
	if got := (Prober{XcodeSelect: xs}).Git(ctx); got != ProblemNoDevTools {
		t.Fatalf("developer directory gone: %q", got)
	}
	script(t, xs, `echo "xcode-select: error: unable to get active developer directory" >&2; exit 2`)
	if got := (Prober{GitPath: "git", XcodeSelect: xs}).Git(ctx); got != ProblemNoDevTools {
		t.Fatalf("no developer tools: %q", got)
	}
	git := filepath.Join(dir, "homebrew", "git")
	script(t, git, `exit 0`)
	if got := (Prober{GitPath: git, XcodeSelect: xs}).Git(ctx); got != "" {
		t.Fatalf("own git: %q", got)
	}
	os.Remove(git)
	if got := (Prober{GitPath: git, XcodeSelect: xs}).Git(ctx); got != ProblemMissing {
		t.Fatalf("own git removed: %q", got)
	}
}
