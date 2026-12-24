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
	if slices.Contains(a, "--disable-slash-commands") || !strings.Contains(joined, "--tools Bash,Edit,Read,Skill,Write") ||
		!strings.Contains(joined, "--plugin-dir "+l.plugin+" --add-dir "+l.plugin) || strings.Count(joined, "--add-dir "+out) != 1 || strings.Contains(joined, "--add-dir "+req.Workspace) {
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
	for _, d := range []string{l.plugin, out} {
		if !slices.Contains(s.Sandbox.Filesystem.DenyWrite, d) {
			t.Errorf("%s may be written", d)
		}
	}
	if to, err := os.Readlink(filepath.Join(l.plugin, "skills", "delta")); err != nil || to != out {
		t.Errorf("link %q %v", to, err)
	}
	if b, err := os.ReadFile(filepath.Join(l.plugin, ".claude-plugin", "plugin.json")); err != nil || !json.Valid(b) {
		t.Errorf("manifest %s %v", b, err)
	}
	done()
	if _, err := os.Stat(l.plugin); !os.IsNotExist(err) {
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
	ini["tools"] = []string{"Bash", "Read", "Edit", "Write", "Skill"}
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
