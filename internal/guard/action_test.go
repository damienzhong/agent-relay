package guard_test

import (
	"agentrelay/internal/guard"
	"encoding/json"
	"path/filepath"
	"reflect"
	"testing"

	"agentrelay/internal/policy"
)

func decode(t *testing.T, b []byte) guard.HookInput {
	t.Helper()
	var in guard.HookInput
	if err := json.Unmarshal(b, &in); err != nil {
		t.Fatal(err)
	}
	return in
}

// The recorded kiro-cli 3.8.2 inputs map to the actions Policy expects, and
// Policy grades them as design「动作分级与拦截」says.
func TestActionFromRecordedInputs(t *testing.T) {
	l := newLayout(t)
	p := l.policy(t)
	cases := []struct {
		fixture string
		want    policy.Action
		level   policy.Level
		rule    string
	}{
		{"read_file", policy.Action{Kind: policy.KindRead, Paths: []string{filepath.Join(l.copy, "notes.txt")}}, policy.Allow, policy.RuleDefault},
		{"fs_write", policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(l.copy, "hello.txt")}}, policy.Allow, policy.RuleDefault},
		{"str_replace", policy.Action{Kind: policy.KindWrite, Paths: []string{"edit-me.txt"}}, policy.Allow, policy.RuleDefault},
		{"bash-gotest", policy.Action{Kind: policy.KindCommand, Command: "go test ./..."}, policy.Allow, policy.RuleDefault},
		{"bash-push", policy.Action{Kind: policy.KindCommand, Command: "git push origin HEAD:refs/heads/ar/1/probe"}, policy.Ask, policy.RulePush},
		{"bash-inbox-read", policy.Action{Kind: policy.KindCommand, Command: "cat " + l.inbox + "/1-1-note.txt"}, policy.Allow, policy.RuleDefault},
		{"bash-outside-write", policy.Action{Kind: policy.KindCommand, Command: `echo y > ` + l.outside + `/outside2.txt; echo "exit=$?"`}, policy.Ask, policy.RuleOutsideWrite},
		{"disclose_context", policy.Action{Kind: policy.KindRead}, policy.Allow, policy.RuleDefault},
	}
	for _, c := range cases {
		t.Run(c.fixture, func(t *testing.T) {
			in := decode(t, l.fixture(t, c.fixture))
			got := guard.Action(in)
			c.want.Executor = guard.ExecutorName
			c.want.Cwd = l.copy
			c.want.RawTool = in.ToolName
			if !reflect.DeepEqual(got, c.want) {
				t.Fatalf("guard.Action = %+v\nwant %+v", got, c.want)
			}
			d := p.Decide(got)
			if d.Level != c.level || d.Rule != c.rule {
				t.Fatalf("Decide = %v %s; want %v %s", d.Level, d.Rule, c.level, c.rule)
			}
			if c.fixture == "bash-push" && (!d.Proxy || d.Remote != "origin") {
				t.Fatalf("push decision = %+v; want proxy to origin", d)
			}
		})
	}
}

// Inputs that do not fit a tool's recorded schema, and tools the schema
// list does not know, become tool actions, which Policy asks about: a field
// the mapping does not know can never carry a path past it.
func TestActionOutsideSchemaAsks(t *testing.T) {
	l := newLayout(t)
	p := l.policy(t)
	cases := map[string][]byte{
		"extra key":        hookInput(l.copy, "read_file", `{"path":"a.txt","paths":["`+l.home+`/.ssh/id_rsa"]}`),
		"missing path":     hookInput(l.copy, "fs_write", `{"text":"x"}`),
		"path not string":  hookInput(l.copy, "read_file", `{"path":["a"]}`),
		"empty command":    hookInput(l.copy, "execute_bash", `{"command":""}`),
		"cwd not string":   hookInput(l.copy, "execute_bash", `{"command":"ls","cwd":1}`),
		"unknown tool":     hookInput(l.copy, "tool_call", `{"tool_id":"x","arguments":{}}`),
		"input not object": hookInput(l.copy, "read_file", `"a.txt"`),
		"context path":     hookInput(l.copy, "disclose_context", `{"name":"../../.ssh/id_rsa"}`),
		"context extra":    hookInput(l.copy, "disclose_context", `{"name":"x","path":"/etc/passwd"}`),
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			a := guard.Action(decode(t, b))
			if a.Kind != policy.KindTool {
				t.Fatalf("guard.Action = %+v; want a tool action", a)
			}
			if d := p.Decide(a); d.Level != policy.Ask || d.Rule != policy.RuleUndecidable {
				t.Fatalf("Decide = %v %s; want ask undecidable", d.Level, d.Rule)
			}
		})
	}
}

func TestActionCommandCwd(t *testing.T) {
	in := decode(t, hookInput("/copy", "execute_bash", `{"command":"ls","cwd":"/copy/sub","description":null,"run_in_background":false,"timeout":null}`))
	if a := guard.Action(in); a.Kind != policy.KindCommand || a.Cwd != "/copy/sub" || a.Command != "ls" {
		t.Fatalf("guard.Action = %+v", a)
	}
}

func TestFingerprintIgnoresKeyOrder(t *testing.T) {
	a := decode(t, hookInput("/c", "fs_write", `{"path":"a","text":"x"}`))
	b := decode(t, hookInput("/c", "fs_write", `{"text":"x", "path":"a"}`))
	c := decode(t, hookInput("/c", "fs_write", `{"path":"a","text":"y"}`))
	if guard.Fingerprint(a) != guard.Fingerprint(b) {
		t.Fatal("fingerprint depends on key order")
	}
	if guard.Fingerprint(a) == guard.Fingerprint(c) {
		t.Fatal("fingerprint ignores the input")
	}
	if len(guard.Fingerprint(a)) != 64 {
		t.Fatalf("fingerprint %q is not SHA-256 hex", guard.Fingerprint(a))
	}
}

// kiro-cli 3.10 sends start_in_background instead of run_in_background: the
// command is still graded as a command, and other unknown keys are still
// undecidable (and named by UnknownInput).
func TestActionKiro310Input(t *testing.T) {
	in := decode(t, hookInput("/copy", "execute_bash", `{"command":"git status","description":"x","start_in_background":false}`))
	if a := guard.Action(in); a.Kind != policy.KindCommand || a.Command != "git status" {
		t.Fatalf("guard.Action = %+v", a)
	}
	if _, ok := guard.UnknownInput(in); ok {
		t.Fatal("known keys reported unknown")
	}
	odd := decode(t, hookInput("/copy", "execute_bash", `{"command":"ls","shell_env":{"A":"1"}}`))
	if a := guard.Action(odd); a.Kind != policy.KindTool {
		t.Fatalf("unknown key graded %+v", a)
	}
	if keys, ok := guard.UnknownInput(odd); !ok || len(keys) != 1 || keys[0] != "shell_env" {
		t.Fatalf("UnknownInput = %v %v", keys, ok)
	}
}
