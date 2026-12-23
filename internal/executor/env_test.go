package executor

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"agentrelay/internal/netproxy"
)

// childEnv runs /usr/bin/env with env (nil: inherit, as exec does) and
// returns what the child saw.
func childEnv(t *testing.T, env []string) map[string]string {
	t.Helper()
	cmd := exec.Command("/usr/bin/env")
	cmd.Env = env
	out, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	vars := map[string]string{}
	for _, line := range strings.Split(strings.TrimSuffix(string(out), "\n"), "\n") {
		name, value, _ := strings.Cut(line, "=")
		vars[name] = value
	}
	return vars
}

func names(vars map[string]string) []string {
	var ns []string
	for n := range vars {
		ns = append(ns, n)
	}
	sort.Strings(ns)
	return ns
}

// The executor process gets exactly the variables design lists, never the
// rest of AgentRelay's own environment.
func TestEnvHasOnlyListedVariables(t *testing.T) {
	b := make([]byte, 8)
	rand.Read(b)
	secret := "synthetic-" + hex.EncodeToString(b)
	t.Setenv("PROBE_SECRET_XYZ", secret)
	// Control: a child that inherits sees the probe, so the checks below
	// would catch a leak.
	if childEnv(t, nil)["PROBE_SECRET_XYZ"] != secret {
		t.Fatal("probe variable not visible to an inheriting child")
	}

	data := t.TempDir()
	base := Env{
		Path:    "/usr/bin:/bin",
		Home:    filepath.Join(data, "home"),
		User:    "synthetic",
		TmpDir:  filepath.Join(data, "tmp"),
		DataDir: data,
	}
	git := Request{Task: 7, Run: 42, Kind: WorkspaceGit, Env: base}
	plain := Request{Task: 8, Run: 43, Kind: WorkspacePlain, Env: base}
	shared := []string{"CARGO_HOME", "GIT_CONFIG_GLOBAL", "GOCACHE", "GOMODCACHE", "HOME", "LANG", "PATH",
		"PIP_CACHE_DIR", "TMPDIR", "USER", "YARN_CACHE_FOLDER", "npm_config_cache"}
	sock := filepath.Join(data, "guard.sock")
	for _, c := range []struct {
		name  string
		env   []string
		extra []string
	}{
		{"kiro git", git.KiroEnv(filepath.Join(data, "kiro"), sock),
			[]string{"AGENTRELAY_RUN", "AGENTRELAY_SOCKET", "AGENTRELAY_TASK", "KIRO_HOME"}},
		{"kiro plain", plain.KiroEnv(filepath.Join(data, "kiro"), sock),
			[]string{"AGENTRELAY_RUN", "AGENTRELAY_SOCKET", "AGENTRELAY_TASK", "KIRO_HOME"}},
		{"codex git", git.CodexEnv(filepath.Join(base.Home, ".codex")), []string{"CODEX_HOME"}},
		{"codex plain", plain.CodexEnv(filepath.Join(base.Home, ".codex")), []string{"CODEX_HOME"}},
	} {
		got := childEnv(t, c.env)
		want := append(append([]string(nil), shared...), c.extra...)
		sort.Strings(want)
		if !reflect.DeepEqual(names(got), want) {
			t.Errorf("%s: variables = %v\nwant %v", c.name, names(got), want)
		}
		for n, v := range got {
			if n == "PROBE_SECRET_XYZ" || strings.Contains(v, secret) {
				t.Errorf("%s: probe leaked as %s", c.name, n)
			}
		}
		if got["GIT_CONFIG_GLOBAL"] != filepath.Join(data, "gitconfig") || got["LANG"] != DefaultLang ||
			got["GOCACHE"] != filepath.Join(data, "cache", "go-build") || got["npm_config_cache"] != filepath.Join(data, "cache", "npm") {
			t.Errorf("%s: values = %v", c.name, got)
		}
	}
	kiro := childEnv(t, git.KiroEnv("/k", sock))
	if kiro["AGENTRELAY_TASK"] != "7" || kiro["AGENTRELAY_RUN"] != "42" || kiro["AGENTRELAY_SOCKET"] != sock ||
		kiro["KIRO_HOME"] != "/k" || kiro["PATH"] != base.Path {
		t.Errorf("kiro values = %v", kiro)
	}
}

// The system proxy reaches the executor processes as both spellings of
// HTTPS_PROXY, HTTP_PROXY and NO_PROXY, the loopback always direct; the
// proxy of AgentRelay's own environment never does.
func TestEnvProxy(t *testing.T) {
	t.Setenv("HTTPS_PROXY", "http://synthetic-inherited:1")
	data := t.TempDir()
	base := Env{Path: "/usr/bin:/bin", Home: filepath.Join(data, "home"), DataDir: data,
		Proxy: netproxy.Settings{HTTP: "127.0.0.1:7890", HTTPS: "127.0.0.1:7890", NoProxy: []string{"10.0.0.0/8"}}}
	np := "localhost,127.0.0.1,::1,10.0.0.0/8"
	for _, env := range [][]string{
		Request{Task: 1, Run: 2, Env: base}.KiroEnv("/k", "/s"),
		Request{Env: base}.CodexEnv("/c"),
	} {
		got := childEnv(t, env)
		for n, want := range map[string]string{
			"HTTPS_PROXY": "http://127.0.0.1:7890", "https_proxy": "http://127.0.0.1:7890",
			"HTTP_PROXY": "http://127.0.0.1:7890", "http_proxy": "http://127.0.0.1:7890",
			"NO_PROXY": np, "no_proxy": np,
		} {
			if got[n] != want {
				t.Errorf("%s = %q, want %q", n, got[n], want)
			}
		}
	}
	base.Proxy = netproxy.Settings{}
	if got := childEnv(t, Request{Env: base}.KiroEnv("/k", "/s")); got["HTTPS_PROXY"] != "" || got["NO_PROXY"] != "" {
		t.Errorf("no system proxy: %v", got)
	}
}

func TestGitConfigFile(t *testing.T) {
	data := t.TempDir()
	home := filepath.Join(t.TempDir(), `home "dir" #1`) // quotes and a comment sign must survive
	if err := os.MkdirAll(home, 0o700); err != nil {
		t.Fatal(err)
	}
	// The owner's own config sets gc.auto too; ours must win.
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = Synthetic Owner\n[gc]\n\tauto = 6700\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := WriteGitConfig(data, home)
	if err != nil {
		t.Fatal(err)
	}
	if path != filepath.Join(data, "gitconfig") {
		t.Fatalf("path = %s", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want := "[include]\n\tpath = \"" + strings.ReplaceAll(filepath.Join(home, ".gitconfig"), `"`, `\"`) + "\"\n" +
		"[gc]\n\tauto = 0\n[maintenance]\n\tauto = false\n"
	if string(b) != want {
		t.Fatalf("content:\n%s\nwant:\n%s", b, want)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode = %v, %v", fi.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(data, ".gitconfig-*")); len(left) != 0 {
		t.Fatalf("temporary files left: %v", left)
	}

	// git itself reads it that way, with the environment the executors get.
	env := (Request{Env: Env{Path: "/usr/bin:/bin", Home: home, DataDir: data}}).CodexEnv(filepath.Join(home, ".codex"))
	env = append(env, "GIT_CONFIG_NOSYSTEM=1") // keep the machine's system config out of the check
	for key, want := range map[string]string{"user.name": "Synthetic Owner", "gc.auto": "0", "maintenance.auto": "false"} {
		cmd := exec.Command("git", "config", "--get", key)
		cmd.Dir = t.TempDir()
		cmd.Env = env
		out, err := cmd.Output()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("git config --get %s = %q, %v; want %q", key, got, err, want)
		}
	}

	// Writing again replaces the file in place.
	if _, err := WriteGitConfig(data, home); err != nil {
		t.Fatal(err)
	}
	if _, err := WriteGitConfig(filepath.Join(data, "missing"), home); err == nil {
		t.Fatal("wrote into a missing directory")
	}
}

// 严格模式（Kiro 的命令沙箱）：缓存和 git 配置放在 TMPDIR 下，git 配置不引用
// ~/.gitconfig，只带用户名和邮箱。
func TestSandboxedEnv(t *testing.T) {
	home, tmp := t.TempDir(), t.TempDir()
	if err := os.WriteFile(filepath.Join(home, ".gitconfig"), []byte("[user]\n\tname = 明忠\n\temail = me@example.com\n[credential]\n\thelper = osxkeychain\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	e := Env{Home: home, TmpDir: tmp, DataDir: "/data", Sandboxed: true}
	if err := PrepareSandbox(context.Background(), e); err != nil {
		t.Fatal(err)
	}
	vars := e.shared()
	if vars["GOCACHE"] != filepath.Join(tmp, "agentrelay-sandbox", "cache", "go-build") || vars["GIT_CONFIG_GLOBAL"] != filepath.Join(tmp, "agentrelay-sandbox", "gitconfig") {
		t.Fatalf("vars %v", vars)
	}
	b, err := os.ReadFile(vars["GIT_CONFIG_GLOBAL"])
	if err != nil || !strings.Contains(string(b), `name = "明忠"`) || !strings.Contains(string(b), `email = "me@example.com"`) || strings.Contains(string(b), "include") || strings.Contains(string(b), "credential") {
		t.Fatalf("git config %v %s", err, b)
	}
	e.Sandboxed = false
	if v := e.shared(); v["GOCACHE"] != "/data/cache/go-build" || v["GIT_CONFIG_GLOBAL"] != "/data/gitconfig" {
		t.Fatalf("not sandboxed %v", v)
	}
}
