package claude

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
)

// 不带工具问一次：没有工具、不留会话，问题只走 stdin；没登录、出错时说明原因，
// 不带出回答里的账号信息。
func TestAsk(t *testing.T) {
	dir := t.TempDir()
	bin, log := filepath.Join(dir, "claude"), filepath.Join(dir, "log")
	script := func(version, answer, end string) {
		s := "#!/bin/sh\nif [ \"$1\" = --version ]; then echo '" + version + " (Claude Code)'; exit 0; fi\nfor a in \"$@\"; do echo \"arg:$a\"; done > '" + log + "'\ncat >> '" + log + "'\nprintf '%s' '" + answer + "'\n" + end + "\n"
		if err := os.WriteFile(bin, []byte(s), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ask := func(model string) (executor.Answer, error) {
		return Ask(context.Background(), bin, executor.Env{Path: "/usr/bin:/bin", Home: dir}, dir, "问题：甲", model, "")
	}
	script(MinVersion, `{"type":"result","subtype":"success","is_error":false,"result":"{\"ops\":[]}","usage":{"input_tokens":10,"cache_creation_input_tokens":200,"cache_read_input_tokens":3000,"output_tokens":7}}`, "")
	a, err := ask("haiku")
	if err != nil || a.Text != `{"ops":[]}` || a.TokensIn != 3210 || a.TokensOut != 7 {
		t.Fatalf("%+v %v", a, err)
	}
	b, _ := os.ReadFile(log)
	got := string(b)
	for _, want := range []string{"arg:--tools\narg:\n", "arg:--no-session-persistence\n", "arg:--restricted\n", "arg:--strict-mcp-config\n", "arg:--model\narg:haiku\n", "\n问题：甲"} {
		if !strings.Contains(got, want) {
			t.Errorf("no %q in %s", want, got)
		}
	}
	if strings.Contains(got, "arg:问题") {
		t.Error("the prompt is in argv")
	}
	script(MinVersion, `{"type":"result","subtype":"success","is_error":true,"api_error_status":429,"result":"limit of you@example.com","usage":{}}`, "exit 1")
	if a, err := ask(""); err == nil || a.Text != "" || strings.Contains(err.Error(), "example.com") || !strings.Contains(err.Error(), "429") {
		t.Errorf("%+v %v", a, err)
	}
	script(MinVersion, "", "exit 1")
	if _, err := ask(""); err == nil {
		t.Error("no answer, no error")
	}
	script("1.0.0", "{}", "")
	if _, err := ask(""); err == nil {
		t.Error("an old version was asked")
	}
	if _, err := ask("--bad"); err == nil {
		t.Error("a flag as the model")
	}
}

// Real Claude Code, one small turn: AGENTRELAY_REAL_CLAUDE=1.
func TestRealAsk(t *testing.T) {
	if os.Getenv("AGENTRELAY_REAL_CLAUDE") != "1" {
		t.Skip("set AGENTRELAY_REAL_CLAUDE=1")
	}
	home, _ := os.UserHomeDir()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	proxy := strings.TrimPrefix(os.Getenv("HTTPS_PROXY"), "http://")
	a, err := Ask(context.Background(), filepath.Join(home, ".local/bin/claude"), executor.Env{Path: "/usr/bin:/bin", Home: home, User: os.Getenv("USER"), DataDir: dir, TmpDir: dir, Proxy: netproxy.Settings{HTTP: proxy, HTTPS: proxy}}, dir,
		"只回答两个字母：OK", "haiku", "")
	if err != nil || !strings.Contains(a.Text, "OK") || a.TokensIn == 0 {
		t.Fatalf("%+v %v", a, err)
	}
	t.Logf("%+v", a)
	if _, err := os.Stat(ProjectDir(home, dir)); err == nil {
		t.Errorf("a session folder was left: %s", ProjectDir(home, dir))
	}
}
