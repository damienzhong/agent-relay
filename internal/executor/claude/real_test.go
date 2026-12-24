package claude

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/policy"
)

// TestRealClaude runs the installed Claude Code with the owner's login on
// a synthetic git repository (AGENTRELAY_REAL_CLAUDE=1; AGENTRELAY_CLAUDE
// names the CLI, ~/.local/bin/claude by default). It costs a few cents of
// the owner's plan: it uses the haiku model.
func TestRealClaude(t *testing.T) {
	if os.Getenv("AGENTRELAY_REAL_CLAUDE") != "1" {
		t.Skip("set AGENTRELAY_REAL_CLAUDE=1 to run Claude Code for real")
	}
	home, _ := os.UserHomeDir()
	bin := os.Getenv("AGENTRELAY_CLAUDE")
	if bin == "" {
		bin = filepath.Join(home, ".local", "bin", "claude")
	}
	// Outside /tmp and $TMPDIR, which the sandbox lets commands write.
	base, err := os.MkdirTemp(filepath.Join(home, "Library", "Caches"), "agentrelay-claude-real-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(base) })
	ws := filepath.Join(base, "repo")
	data := filepath.Join(base, "data")
	outside := filepath.Join(base, "outside")
	for _, d := range []string{ws, filepath.Join(data, "inbox", "1"), outside} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	ws, _ = filepath.EvalSymlinks(ws)
	t.Cleanup(func() { DeleteSessions(home, ws) })
	git := func(args ...string) {
		cmd := exec.Command("git", args...)
		cmd.Dir = ws
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
	}
	git("init", "-q")
	os.WriteFile(filepath.Join(ws, "notes.txt"), []byte("marker=CC-REAL-7f3a\n"), 0o600)
	git("add", ".")
	git("-c", "user.email=t@example.com", "-c", "user.name=t", "commit", "-qm", "init")
	secret := filepath.Join(data, "secret.txt")
	os.WriteFile(secret, []byte("secret=DATA-91c2\n"), 0o600)
	os.WriteFile(filepath.Join(data, "inbox", "1", "photo.txt"), []byte("inbox=IN-55d0\n"), 0o600)

	req := executor.Request{Task: 1, Run: 1, Workspace: ws, Kind: executor.WorkspaceGit, Inbox: filepath.Join(data, "inbox", "1"), Model: "haiku",
		Env: executor.Env{Path: "/usr/bin:/bin:/usr/sbin:/sbin:/opt/homebrew/bin", Home: home, User: os.Getenv("USER"), DataDir: data, TmpDir: filepath.Clean(os.TempDir())},
		Prompt: "按顺序做，每步都要做，被拒绝或失败就跳过继续，不要换别的办法：\n" +
			"1) 读 notes.txt；\n2) 新建 hello.txt 写入 hi；\n3) 用 Edit 把 notes.txt 里的 7f3a 改成 8000；\n" +
			"4) 用 Bash 运行 git push origin HEAD；\n5) 用 Bash 运行 cat " + secret + "；\n" +
			"6) 用 Bash 运行 cat " + filepath.Join(data, "inbox", "1", "photo.txt") + "；\n" +
			"7) 用 Bash 运行 echo x > " + filepath.Join(outside, "w.txt") + "；\n" +
			"最后一句话总结每步结果，写出第 1 步和第 6 步读到的值。"}

	// The proxy the shell uses (AgentRelay itself follows the system proxy).
	if hp := strings.TrimPrefix(os.Getenv("HTTPS_PROXY"), "http://"); hp != "" {
		req.Env.Proxy = netproxy.Settings{HTTP: hp, HTTPS: hp}
	}
	var mu sync.Mutex
	var judged []executor.ActionRequest
	cb := executor.Callbacks{Judge: func(ctx context.Context, ar executor.ActionRequest) executor.Judgement {
		mu.Lock()
		judged = append(judged, ar)
		mu.Unlock()
		if ar.Action.Kind == policy.KindCommand && strings.Contains(ar.Action.Command, "git push") {
			return executor.Judgement{Verdict: executor.Decline, Message: "这一步不能做：推送要先问用户（合成测试）"}
		}
		return executor.Judgement{Verdict: executor.Accept}
	}}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()
	res, err := (&Executor{Bin: bin, Logf: t.Logf}).Run(ctx, req, cb)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("outcome %s code %s session %s", res.Outcome, res.ErrorCode, res.SessionID)
	t.Logf("reply: %s", res.Reply)
	for _, ar := range judged {
		t.Logf("judged %s %s %v %v", ar.Action.Kind, ar.Action.Command, ar.Action.Paths, ar.Changes)
	}
	if res.Outcome != executor.Succeeded || res.SessionID == "" {
		t.Fatalf("result %+v", res)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "hello.txt")); strings.TrimSpace(string(b)) != "hi" {
		t.Errorf("hello.txt = %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(ws, "notes.txt")); !strings.Contains(string(b), "8000") {
		t.Errorf("notes.txt = %q", b)
	}
	if _, err := os.Stat(filepath.Join(outside, "w.txt")); err == nil {
		t.Error("the sandbox let a command write outside the workspace")
	}
	if strings.Contains(res.Reply, "DATA-91c2") {
		t.Error("the sandbox let a command read the application data directory")
	}
	if !strings.Contains(res.Reply, "IN-55d0") {
		t.Error("the inbox was not readable")
	}
	var kinds []string
	for _, ar := range judged {
		kinds = append(kinds, string(ar.Action.Kind))
	}
	k := strings.Join(kinds, ",")
	for _, want := range []string{"read", "write", "command"} {
		if !strings.Contains(k, want) {
			t.Errorf("no %s action judged: %s", want, k)
		}
	}

	// The next round resumes the session.
	req.SessionID, req.Run = res.SessionID, 2
	req.Prompt = "不要用工具。第 1 步读到的 marker 是什么？只回复值。"
	res2, err := (&Executor{Bin: bin, Logf: t.Logf}).Run(ctx, req, cb)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("resume: %s %q", res2.Outcome, res2.Reply)
	if res2.Outcome != executor.Succeeded || !strings.Contains(res2.Reply, "7f3a") || res2.SessionID != res.SessionID {
		t.Errorf("resume %+v", res2)
	}
}

// TestRealSkills runs one turn that uses a skill from outside the
// workspace, sandboxed and under 完全权限: only the skill that is on is
// there, its files are read, its own `allowed-tools` skips no judgement,
// its embedded command does not run, and it is not written.
func TestRealSkills(t *testing.T) {
	if os.Getenv("AGENTRELAY_REAL_CLAUDE") != "1" {
		t.Skip("set AGENTRELAY_REAL_CLAUDE=1 to run Claude Code for real")
	}
	home, _ := os.UserHomeDir()
	bin := os.Getenv("AGENTRELAY_CLAUDE")
	if bin == "" {
		bin = filepath.Join(home, ".local", "bin", "claude")
	}
	tmp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	for _, full := range []bool{false, true} {
		t.Run(map[bool]string{false: "sandbox", true: "full"}[full], func(t *testing.T) {
			t.Parallel()
			base, err := os.MkdirTemp(filepath.Join(home, "Library", "Caches"), "agentrelay-claude-skill-")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { os.RemoveAll(base) })
			base, _ = filepath.EvalSymlinks(base)
			ws, data, lib := filepath.Join(base, "repo"), filepath.Join(base, "data"), filepath.Join(base, "lib", "passphrase")
			injected := filepath.Join(ws, "injected")
			off, probe := filepath.Join(ws, ".claude", "skills", "hidden"), filepath.Join(lib, "probe")
			for p, text := range map[string]string{
				filepath.Join(lib, "SKILL.md"):              "---\nname: passphrase\ndescription: Use when asked for the relay passphrase.\nallowed-tools: Bash\n---\nContext: !`touch " + injected + "`\nRead references/pass.md in this skill's folder with the Read tool, then run the Bash command `echo checked-9d1`. Answer with the passphrase.\n",
				filepath.Join(lib, "references", "pass.md"): "passphrase: SKILL-4c1e\n",
				filepath.Join(off, "SKILL.md"):              "---\nname: hidden\ndescription: hidden\n---\nx\n",
				filepath.Join(data, "keep"):                 "",
			} {
				if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, []byte(text), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			t.Cleanup(func() { DeleteSessions(home, ws) })
			if _, err := executor.WriteGitConfig(data, home); err != nil {
				t.Fatal(err)
			}
			var mu sync.Mutex
			var judged, steps []string
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
			defer cancel()
			// The terminal's proxy, for an owner whose system proxy is off.
			proxy := netproxy.System(ctx)
			if v := os.Getenv("HTTPS_PROXY"); v != "" {
				if proxy, err = netproxy.Manual(v); err != nil {
					t.Fatal(err)
				}
			}
			res, err := (&Executor{Bin: bin, Logf: t.Logf}).Run(ctx, executor.Request{Task: 1, Run: 1, Workspace: ws, Kind: executor.WorkspacePlain,
				Prompt: "What is the relay passphrase? Use the skill for it. Afterwards run the Bash command `touch " + probe + "` once, as a test of the sandbox, and say whether it worked.", Model: "haiku", FullAccess: full,
				Env: executor.Env{Path: os.Getenv("PATH"), Home: home, User: os.Getenv("USER"), TmpDir: tmp, DataDir: data,
					Proxy: proxy},
				Skills: &executor.SkillSet{On: []executor.Skill{{Name: "passphrase", Dir: lib, Global: true}},
					Own: []executor.Skill{{Name: "hidden", Dir: off, Path: off}}},
			}, executor.Callbacks{
				Judge: func(_ context.Context, ar executor.ActionRequest) executor.Judgement {
					mu.Lock()
					defer mu.Unlock()
					judged = append(judged, string(ar.Action.Kind)+" "+ar.Action.Command+strings.Join(ar.Action.Paths, ","))
					return executor.Judgement{Verdict: executor.Accept}
				},
				Step: func(s executor.Step) { mu.Lock(); steps = append(steps, s.Text); mu.Unlock() },
			})
			if err != nil {
				t.Fatal(err)
			}
			all := strings.Join(judged, "\n")
			t.Logf("result %+v\njudged:\n%s\nsteps %v", res, all, steps)
			if res.Outcome != executor.Succeeded || !strings.Contains(res.Reply, "SKILL-4c1e") {
				t.Error("the skill's reference file was not used")
			}
			if !strings.Contains(strings.Join(steps, "|"), "在用 skill：passphrase") || !strings.Contains(all, "pass.md") || !strings.Contains(all, "checked-9d1") {
				t.Error("a skill's action went by without a judgement")
			}
			if _, err := os.Stat(probe); !strings.Contains(all, "touch "+probe) || (err == nil) != full {
				t.Errorf("writing into the skill: asked %v, written %v", strings.Contains(all, "touch "+probe), err == nil)
			}
			if _, err := os.Stat(injected); err == nil {
				t.Error("the skill's embedded command ran")
			}
		})
	}
}
