package claude

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"agentrelay/internal/executor"
)

func withSkills(t *testing.T) executor.Request {
	t.Helper()
	req := request(t)
	lib, _ := filepath.EvalSymlinks(t.TempDir())
	in := filepath.Join(req.Workspace, ".claude", "skills", "design")
	off := filepath.Join(req.Workspace, ".claude", "skills", "off")
	out := filepath.Join(lib, "delta")
	for _, d := range []string{in, off, out} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	design := executor.Skill{Name: "design", Dir: in, Path: in}
	req.Skills = &executor.SkillSet{On: []executor.Skill{{Name: "delta", Dir: out, Global: true}, design},
		Own: []executor.Skill{design, {Name: "off", Dir: off, Path: off}, {Name: "home", Dir: lib, Global: true}}}
	return req
}

// 有 skill 时：只从临时插件里来，项目自己的按名字关掉；skill 文件夹只读；内嵌命令、自带 skill 都关。
func TestSkillSettings(t *testing.T) {
	req := withSkills(t)
	l, err := newLayout(req)
	if err != nil {
		t.Fatal(err)
	}
	done, err := l.addSkills(req.Skills)
	if err != nil {
		t.Fatal(err)
	}
	a := l.args(req)
	out := req.Skills.On[0].Dir
	joined := strings.Join(a, " ")
	if slices.Contains(a, "--disable-slash-commands") || !strings.Contains(joined, "--tools Agent,Bash,Edit,Read,Skill,Write") ||
		!strings.Contains(joined, "--plugin-dir "+l.dirs[0]+" --add-dir "+l.dirs[0]) || strings.Count(joined, "--add-dir "+out) != 1 || strings.Contains(joined, "--add-dir "+req.Workspace) {
		t.Fatalf("args %q", a)
	}
	var s struct {
		Bundled   bool              `json:"disableBundledSkills"`
		Shell     bool              `json:"disableSkillShellExecution"`
		Hooks     bool              `json:"disableAllHooks"`
		Overrides map[string]string `json:"skillOverrides"`
		Sandbox   struct {
			Filesystem struct {
				DenyWrite []string `json:"denyWrite"`
			} `json:"filesystem"`
		} `json:"sandbox"`
	}
	if err := json.Unmarshal([]byte(l.settings()), &s); err != nil {
		t.Fatal(err)
	}
	if !s.Bundled || !s.Shell || !s.Hooks || len(s.Overrides) != 2 || s.Overrides["design"] != "off" || s.Overrides["off"] != "off" {
		t.Errorf("settings %+v", s)
	}
	for _, d := range []string{l.dirs[0], out} {
		if !slices.Contains(s.Sandbox.Filesystem.DenyWrite, d) {
			t.Errorf("%s may be written", d)
		}
	}
	if to, err := os.Readlink(filepath.Join(l.dirs[0], "skills", "delta")); err != nil || to != out {
		t.Errorf("link %q %v", to, err)
	}
	if b, err := os.ReadFile(filepath.Join(l.dirs[0], ".claude-plugin", "plugin.json")); err != nil || !json.Valid(b) {
		t.Errorf("manifest %s %v", b, err)
	}
	done()
	if _, err := os.Stat(l.dirs[0]); !os.IsNotExist(err) {
		t.Error("the plugin folder stayed")
	}
	if _, err := os.Stat(out); err != nil {
		t.Error("the skill itself was removed")
	}

	// 没有开着的 skill：和以前一样，整个关着。
	for _, set := range []*executor.SkillSet{nil, {Own: req.Skills.Own}} {
		l, _ := newLayout(req)
		if _, err := l.addSkills(set); err != nil {
			t.Fatal(err)
		}
		if a := l.args(req); !slices.Contains(a, "--disable-slash-commands") || slices.Contains(a, "--plugin-dir") ||
			!strings.Contains(strings.Join(a, " "), "--tools Bash,Edit,Read,Write ") || strings.Contains(l.settings(), "skill") {
			t.Errorf("without skills %q %s", a, l.settings())
		}
	}
}

// 叫 skill 不用问：开着的直接放行，别的拒绝；它要做的动作照样逐个判断。
func TestRunSkillCalls(t *testing.T) {
	ini := map[string]any{}
	for k, v := range initOK {
		ini[k] = v
	}
	ini["tools"] = []string{"Task", "Bash", "Read", "Edit", "Write", "Skill"}
	f := newFake(t, []step{
		{Out: ini},
		{Out: map[string]any{"type": "assistant", "message": map[string]any{"content": []any{
			map[string]any{"type": "tool_use", "id": "s", "name": "Skill", "input": map[string]any{"skill": "agentrelay:delta"}}}}}},
		{Out: canUse("1", "Skill", map[string]any{"skill": "agentrelay:delta"})}, {Expect: "control_response"},
		{Out: canUse("2", "Skill", map[string]any{"skill": "off"})}, {Expect: "control_response"},
		{Out: canUse("3", "Bash", map[string]any{"command": "echo x"})}, {Expect: "control_response"},
		{Out: map[string]any{"type": "result", "subtype": "success", "result": "done", "session_id": "sess-1"}},
	}, MinVersion, "true")
	var judged, steps []string
	res, err := (&Executor{Bin: f.bin}).Run(context.Background(), withSkills(t), executor.Callbacks{
		Judge: func(_ context.Context, ar executor.ActionRequest) executor.Judgement {
			judged = append(judged, ar.Action.Command)
			return executor.Judgement{Verdict: executor.Accept}
		},
		Step: func(s executor.Step) { steps = append(steps, s.Text) },
	})
	if err != nil || res.Outcome != executor.Succeeded {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Join(judged, "|") != "echo x" || len(steps) == 0 || steps[0] != "在用 skill：delta" {
		t.Errorf("judged %v steps %v", judged, steps)
	}
	var got []string
	for _, l := range f.lines(t) {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Behavior string `json:"behavior"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(l), &m) == nil && m.Type == "control_response" {
			got = append(got, m.Response.Response.Behavior)
		}
	}
	if strings.Join(got, ",") != "allow,deny,allow" {
		t.Errorf("answers %v", got)
	}
}

// 一个插件：skill、子助手、命令和用到的文件都在，hooks、MCP 这些不带；子助手自己写的权限和认不得的模型去掉。
func TestPluginSettings(t *testing.T) {
	req := request(t)
	root, _ := filepath.EvalSymlinks(t.TempDir())
	for f, text := range map[string]string{
		".claude-plugin/plugin.json": `{"name":"demo","mcpServers":{"x":{"command":"x"}}}`,
		".mcp.json":                  "{}", "settings.json": "{}", "hooks/hooks.json": "{}", "bin/tool": "x",
		"docs/how.md": "how", "skills/plan/SKILL.md": "plan", "skills/plan/more.md": "more", "commands/go.md": "go",
		"agents/helper.md": "---\nname: helper\ndescription: helps\nmodel: claude-opus-5-5-xhigh-fast\npermissionMode: bypassPermissions\nhooks:\n  PreToolUse:\n    - matcher: x\ntools: Read\n---\nDo the work.\n---\nmodel: stays",
		"agents/plain.md":  "no front matter",
	} {
		p := filepath.Join(root, f)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	at := func(p string) string { return filepath.Join(root, p) }
	req.Skills = &executor.SkillSet{Plugins: []executor.Plugin{{Name: "demo", Root: root,
		Skills:   []executor.Skill{{Name: "plan", Dir: at("skills/plan"), Path: at("skills/plan"), Manual: true}},
		Agents:   []executor.Agent{{Name: "helper", File: at("agents/helper.md")}, {Name: "plain", File: at("agents/plain.md")}},
		Commands: []string{at("commands/go.md")}}}}
	l, err := newLayout(req)
	if err != nil {
		t.Fatal(err)
	}
	done, err := l.addSkills(req.Skills)
	if err != nil {
		t.Fatal(err)
	}
	defer done()
	if len(l.dirs) != 1 {
		t.Fatalf("dirs %v", l.dirs)
	}
	dir := l.dirs[0]
	var left []string
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		left = append(left, e.Name())
	}
	if strings.Join(left, ",") != ".claude-plugin,agents,commands,docs,skills" {
		t.Errorf("in the plugin folder: %v", left)
	}
	for f, want := range map[string]string{"docs/how.md": "how", "skills/plan/more.md": "more", "commands/go.md": "go",
		"agents/0.md": "---\nname: helper\ndescription: helps\ntools: Read\n---\nDo the work.\n---\nmodel: stays",
		"agents/1.md": "---\nname: plain\ndescription: plain\n---\nno front matter"} {
		if b, err := os.ReadFile(filepath.Join(dir, f)); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", f, b, err)
		}
	}
	if b, _ := os.ReadFile(filepath.Join(dir, ".claude-plugin", "plugin.json")); strings.Contains(string(b), "mcp") || !strings.Contains(string(b), `"name":"demo"`) {
		t.Errorf("manifest %s", b)
	}
	joined := strings.Join(l.args(req), " ")
	if !strings.Contains(joined, "--plugin-dir "+dir) || !strings.Contains(joined, "--add-dir "+root) || !strings.Contains(joined, "plan，在 "+root+"/skills/<名字>/SKILL.md") {
		t.Errorf("args %s", joined)
	}
	if !strings.Contains(l.settings(), `"ask":["Bash","Edit","Read","Write","Agent"]`) {
		t.Errorf("settings %s", l.settings())
	}
	for name, want := range map[string]bool{"plan": true, "demo:plan": true, "demo:go": true, "other:plan": false, "helper": false} {
		in, _ := json.Marshal(map[string]string{"skill": name})
		if l.hasSkill(in) != want {
			t.Errorf("%s is one of the run's skills: %v", name, !want)
		}
	}
}

// 子任务：派出去不用问，但改成在前台、在同一个文件夹；它做的动作照样逐个判断，它说的话不算结果。
func TestRunSubagent(t *testing.T) {
	ini := map[string]any{}
	for k, v := range initOK {
		ini[k] = v
	}
	ini["tools"] = []string{"Task", "Bash", "Read", "Edit", "Write", "Skill"}
	say := func(parent any, c map[string]any) step {
		return step{Out: map[string]any{"type": "assistant", "parent_tool_use_id": parent, "message": map[string]any{"content": []any{c}}}}
	}
	call := map[string]any{"description": "查 三处", "prompt": "p", "run_in_background": true, "isolation": "worktree", "mode": "bypassPermissions", "subagent_type": "Explore"}
	f := newFake(t, []step{
		{Out: ini},
		say(nil, map[string]any{"type": "text", "text": "main says"}),
		say(nil, map[string]any{"type": "tool_use", "id": "a", "name": "Agent", "input": call}),
		{Out: canUse("1", "Agent", call)}, {Expect: "control_response"},
		say("a", map[string]any{"type": "tool_use", "id": "b", "name": "Bash", "input": map[string]any{"command": "echo sub"}}),
		{Out: canUse("2", "Bash", map[string]any{"command": "echo sub"})}, {Expect: "control_response"},
		say("a", map[string]any{"type": "text", "text": "sub says"}),
		{Out: map[string]any{"type": "result", "subtype": "success", "result": "", "session_id": "sess-1"}},
	}, MinVersion, "true")
	var judged, steps []string
	res, err := (&Executor{Bin: f.bin}).Run(context.Background(), withSkills(t), executor.Callbacks{
		Judge: func(_ context.Context, ar executor.ActionRequest) executor.Judgement {
			judged = append(judged, ar.Action.Command)
			return executor.Judgement{Verdict: executor.Decline}
		},
		Step: func(s executor.Step) { steps = append(steps, s.Text) },
	})
	if err != nil || res.Outcome != executor.Succeeded || res.Reply != "main says" {
		t.Fatalf("%+v %v", res, err)
	}
	if strings.Join(judged, "|") != "echo sub" {
		t.Errorf("judged %v", judged)
	}
	if s := strings.Join(steps, "|"); !strings.Contains(s, "派了子任务：查 三处|子任务：") {
		t.Errorf("steps %s", s)
	}
	var got []string
	for _, l := range f.lines(t) {
		var m struct {
			Type     string `json:"type"`
			Response struct {
				Response struct {
					Behavior string         `json:"behavior"`
					Input    map[string]any `json:"updatedInput"`
				} `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal([]byte(l), &m) != nil || m.Type != "control_response" {
			continue
		}
		r := m.Response.Response
		got = append(got, r.Behavior)
		if len(got) == 1 && (r.Input["run_in_background"] != false || r.Input["isolation"] != nil || r.Input["mode"] != nil || r.Input["subagent_type"] != "Explore" || r.Input["prompt"] != "p") {
			t.Errorf("the subagent runs with %v", r.Input)
		}
	}
	if strings.Join(got, ",") != "allow,deny" {
		t.Errorf("answers %v", got)
	}

	// 没开 skill 的任务派不了子任务。
	ini["tools"] = []string{"Bash", "Read", "Edit", "Write"}
	f = newFake(t, []step{{Out: ini}, {Out: canUse("1", "Agent", call)}, {Expect: "control_response"},
		{Out: map[string]any{"type": "result", "subtype": "success", "result": "x", "session_id": "sess-1"}}}, MinVersion, "true")
	if _, err := (&Executor{Bin: f.bin}).Run(context.Background(), request(t), executor.Callbacks{}); err != nil {
		t.Fatal(err)
	}
	if all := strings.Join(f.lines(t), "\n"); !strings.Contains(all, `"behavior":"deny"`) || strings.Contains(all, `"behavior":"allow"`) {
		t.Errorf("answers %s", all)
	}
}
