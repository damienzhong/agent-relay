package kiro

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

func readAgent(t *testing.T, e *tenv) agentConfig {
	t.Helper()
	b, err := os.ReadFile(AgentFile(e.kiroHome, 1))
	if err != nil {
		t.Fatal(err)
	}
	var a agentConfig
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	fi, _ := os.Stat(AgentFile(e.kiroHome, 1))
	if fi.Mode().Perm() != 0o600 {
		t.Fatalf("agent file mode %v", fi.Mode())
	}
	return a
}

func ruleFor(a agentConfig, capability string, match string) *rule {
	for i, r := range a.Permissions.Rules {
		if r.Capability == capability && len(r.Match) > 0 && r.Match[0] == match {
			return &a.Permissions.Rules[i]
		}
	}
	return nil
}

// The dedicated agent of design「Kiro 执行器」: three tools, no MCP, no
// powers, the v3 hook calling the app's agentrelay, and the permission
// rules that give the sandbox its boundary.
func TestAgentConfig(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	a := readAgent(t, e)
	if a.Name != "agentrelay-1" || !reflect.DeepEqual(a.Tools, []string{"read", "write", "shell"}) ||
		a.IncludeMCPJSON || a.IncludePowers || len(a.MCPServers) != 0 {
		t.Fatalf("agent %+v", a)
	}
	wantHook := hook{Name: "agentrelay-guard", Trigger: "PreToolUse", Matcher: "*",
		Action: hookAction{Type: "command", Command: HookCommand(e.srv.Executable())}, Timeout: 150}
	if len(a.Hooks) != 1 || a.Hooks[0] != wantHook {
		t.Fatalf("hooks %+v", a.Hooks)
	}
	cred := filepath.Join(e.home, ".ssh")
	for _, c := range []string{"fs_read", "fs_write"} {
		r := ruleFor(a, c, cred)
		if r == nil || r.Effect != "deny" || !contains(r.Match, filepath.Join(e.home, "Library/Application Support/kiro-cli")) {
			t.Fatalf("%s credential rule %+v", c, r)
		}
	}
	read := ruleFor(a, "fs_read", e.appData)
	if read == nil || read.Effect != "deny" {
		t.Fatalf("app data read rule %+v", read)
	}
	for _, p := range []string{e.inbox} {
		if !contains(read.Exclude, p) {
			t.Fatalf("app data read rule does not exclude %s: %v", p, read.Exclude)
		}
	}
	// The secret file (R6.5) is under the denied tree and in no exclusion.
	secrets := filepath.Join(e.appData, "secrets.json")
	for _, ex := range read.Exclude {
		if p := strings.TrimSuffix(ex, "/**"); secrets == p || strings.HasPrefix(secrets, p+"/") {
			t.Fatalf("the app data read rule lets %s through: %s", secrets, ex)
		}
	}
	write := ruleFor(a, "fs_write", e.appData)
	if write == nil || write.Effect != "deny" || contains(write.Exclude, e.inbox) || !contains(write.Exclude, sandboxCache(e.tmp)) {
		t.Fatalf("app data write rule %+v", write)
	}
	if r := ruleFor(a, "fs_write", e.inbox); r == nil || r.Effect != "deny" {
		t.Fatalf("inbox write rule %+v", r)
	}
	all := ruleFor(a, "fs_write", "/**")
	if all == nil || all.Effect != "deny" {
		t.Fatalf("/** rule %+v", all)
	}
	wantWritable := []string{e.ws, e.tmp, sandboxCache(e.tmp)}
	for _, p := range wantWritable {
		if !contains(all.Exclude, p) || !contains(all.Exclude, p+"/**") {
			t.Fatalf("/** rule does not exclude %s: %v", p, all.Exclude)
		}
	}
	if len(all.Exclude) != 2*len(wantWritable) {
		t.Fatalf("/** rule excludes more than the writable range: %v", all.Exclude)
	}
	config := ruleFor(a, "fs_write", filepath.Join(e.ws, ".kiro"))
	if config == nil || config.Effect != "deny" {
		t.Fatalf("workspace config rule %+v", config)
	}
	for _, c := range []string{".kiro", ".codex", ".git/config", ".git/hooks"} {
		if p := filepath.Join(e.ws, c); !contains(config.Match, p) || !contains(config.Match, p+"/**") {
			t.Fatalf("workspace config rule does not deny %s: %v", c, config.Match)
		}
	}
	for file, want := range map[string]string{
		SandboxFile(e.kiroHome): `{"enabled":true,"fsMode":"allow","networkAccess":"DEFAULT_ALLOWED"}`,
		CLIFile(e.kiroHome):     `{"app.disableAutoupdates":true}`,
	} {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		var got any
		json.Unmarshal(b, &got)
		compact, _ := json.Marshal(got)
		if string(compact) != want {
			t.Fatalf("%s = %s; want %s", filepath.Base(file), compact, want)
		}
	}
}

// A plain workspace has the same writable range: the workspace, $TMPDIR
// and the cache.
func TestAgentConfigPlain(t *testing.T) {
	e := newEnv(t, executor.WorkspacePlain)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	all := ruleFor(readAgent(t, e), "fs_write", "/**")
	want := trees(e.ws, e.tmp, sandboxCache(e.tmp))
	if all == nil || !reflect.DeepEqual(all.Exclude, want) {
		t.Fatalf("/** excludes %v; want %v", all.Exclude, want)
	}
}

// A workspace with several folders (design「工作区」多个文件夹): every
// folder is writable with its configuration denied, and the agent prompt
// lists every folder's real path.
func TestAgentConfigMoreFolders(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	web := filepath.Join(e.root, "web")
	if err := os.MkdirAll(web, 0o700); err != nil {
		t.Fatal(err)
	}
	e.req.MoreFolders = []string{web}
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	a := readAgent(t, e)
	webReal, _ := filepath.EvalSymlinks(web)
	all := ruleFor(a, "fs_write", "/**")
	want := trees(e.ws, webReal, e.tmp, sandboxCache(e.tmp))
	if all == nil || !reflect.DeepEqual(all.Exclude, want) {
		t.Fatalf("/** excludes %v; want %v", all.Exclude, want)
	}
	config := ruleFor(a, "fs_write", filepath.Join(e.ws, ".kiro"))
	for _, c := range policy.WorkspaceConfig {
		for _, f := range []string{e.ws, webReal} {
			if p := filepath.Join(f, c); config == nil || !contains(config.Match, p) || !contains(config.Match, p+"/**") {
				t.Fatalf("config rule does not deny %s", p)
			}
		}
	}
	if !strings.HasPrefix(a.Prompt, executor.FileReturnInstructions) || !strings.Contains(a.Prompt, e.ws+"（当前目录）") ||
		!strings.Contains(a.Prompt, "\n- "+webReal) {
		t.Fatalf("prompt %q", a.Prompt)
	}
}

// Paths with Kiro pattern syntax cannot be written as literal rules: a
// deny rule would not match and the round would run unprotected.
func TestGlobCharactersRefused(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	e.req.Env.Home = filepath.Join(e.root, "home[1]")
	os.MkdirAll(e.req.Env.Home, 0o700)
	e.refused(e.run().Result, ErrPathUnsupported, "")
}

// The hook command survives paths with spaces and quotes: /bin/sh reads
// back the same path.
func TestHookCommandQuoting(t *testing.T) {
	for _, p := range []string{
		"/Applications/AgentRelay.app/Contents/MacOS/agentrelay",
		"/Users/a b/Applications/Agent Relay.app/Contents/MacOS/agentrelay",
		"/tmp/it's here/agentrelay", `/tmp/$(touch x)/a"b` + "`c`",
	} {
		cmd := strings.TrimSuffix(HookCommand(p), " guard")
		out, err := exec.Command("/bin/sh", "-c", "printf %s "+cmd).Output()
		if err != nil || string(out) != p {
			t.Fatalf("%q quoted as %s reads back %q (%v)", p, cmd, out, err)
		}
		if !strings.HasSuffix(HookCommand(p), " guard") {
			t.Fatal("no guard argument")
		}
	}
}

// The credential locations of the rules are Policy's 凭据位置.
func TestCredentialsMatchPolicy(t *testing.T) {
	home := t.TempDir()
	p, err := policy.New(policy.Env{Home: home, AppDataDir: filepath.Join(home, "ad"), WorkspaceKind: policy.WorkspacePlain,
		Workspace: filepath.Join(home, "ws")})
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range credentialPaths {
		d := p.Decide(policy.Action{Kind: policy.KindRead, Paths: []string{filepath.Join(home, c, "x")}})
		if d.Level != policy.Deny || d.Rule != policy.RuleCredential {
			t.Fatalf("%s: %v %s; Policy does not treat it as a credential location", c, d.Level, d.Rule)
		}
	}
}

func TestContinuePrompts(t *testing.T) {
	if got := ApprovedPrompt("推送 ar/1/x"); got != "主人已同意：推送 ar/1/x。这一轮里其他需要确认的操作也已放行，继续完成任务。"+stillNeeded {
		t.Fatal(got)
	}
	if got := ApprovedProxyPrompt("推送 ar/1/x", "已推送到 origin"); got != "主人已同意：推送 ar/1/x。AgentRelay 已代为执行，结果：已推送到 origin。不要自己再执行这一步，继续完成任务。" {
		t.Fatal(got)
	}
	if got := DeclinedPrompt("部署"); got != "主人没有同意：部署。跳过这一步，完成其余工作，并在结果里说明哪一步没做。" {
		t.Fatal(got)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// 完全权限: the agent has no permission rules and sandbox.json turns
// kiro-cli's sandbox off; the hook stays.
func TestAgentConfigFullAccess(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	e.req.FullAccess = true
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	a := readAgent(t, e)
	if len(a.Permissions.Rules) != 0 || len(a.Hooks) != 1 {
		t.Fatalf("agent %+v", a)
	}
	b, err := os.ReadFile(SandboxFile(e.kiroHome))
	if err != nil || strings.TrimSpace(string(b)) != strings.TrimSpace(string(sandboxOffJSON)) {
		t.Fatalf("sandbox.json %s %v", b, err)
	}
	e.req.FullAccess = false
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	if a := readAgent(t, e); len(a.Permissions.Rules) == 0 {
		t.Fatal("rules missing after turning full access off")
	}
	if b, _ := os.ReadFile(SandboxFile(e.kiroHome)); strings.TrimSpace(string(b)) != strings.TrimSpace(string(sandboxJSON)) {
		t.Fatalf("sandbox.json after turning full access off: %s", b)
	}
}

// 「和 IDE 一样」 (Loose): like 完全权限 for kiro-cli, no permission rules
// and the sandbox off, the hook kept; a hook file of the folder nobody let
// run does not keep it from starting, as in the IDE. An agent named
// agentrelay* still does: it would drop the hook.
func TestAgentConfigLoose(t *testing.T) {
	e := newEnv(t, executor.WorkspaceGit)
	e.req.Loose = true
	hook := filepath.Join(e.req.Workspace, ".kiro", "hooks", "fmt.json")
	if err := os.MkdirAll(filepath.Dir(hook), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte(`{"hooks":[{"trigger":"Stop","action":{"type":"command","command":"true"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	if r := e.run().Result; r.Outcome != executor.Succeeded {
		t.Fatalf("result %+v", r)
	}
	a := readAgent(t, e)
	if len(a.Permissions.Rules) != 0 || len(a.Hooks) != 1 {
		t.Fatalf("agent %+v", a)
	}
	if b, _ := os.ReadFile(SandboxFile(e.kiroHome)); strings.TrimSpace(string(b)) != strings.TrimSpace(string(sandboxOffJSON)) {
		t.Fatalf("sandbox.json %s", b)
	}
	e = newEnv(t, executor.WorkspaceGit)
	e.req.Loose = true
	agent := filepath.Join(e.req.Workspace, ".kiro", "agents", "agentrelay-x.json")
	if err := os.MkdirAll(filepath.Dir(agent), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(agent, []byte(`{"name":"agentrelay-x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	e.script(fakeScript{Stream: "stream-success.jsonl"})
	e.refused(e.run().Result, ErrAgentOverride, "")
}

// sandboxCache is the cache of a 严格模式 run (under TMPDIR).
func sandboxCache(tmp string) string { return filepath.Join(executor.SandboxDir(tmp), "cache") }
