package claude

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"agentrelay/internal/executor"
)

// The initialize answer of Claude Code 2.1.358, shortened.
const initModels = `{"type":"control_response","response":{"subtype":"success","request_id":"agentrelay-models","response":{"commands":[],"models":[
{"value":"default","resolvedModel":"claude-opus-5-6","displayName":"Default (recommended)","description":"Opus 5.6","supportsEffort":true,"supportedEffortLevels":["low","high","max"]},
{"value":"opus","resolvedModel":"claude-opus-5-6","displayName":"Opus 5.6","description":"Complex work","supportsEffort":true,"supportedEffortLevels":["low","high","max"]},
{"value":"claude-haiku-4-5-20251001","resolvedModel":"claude-haiku-4-5-20251001","displayName":"Haiku 4.5","description":"Fast"},
{"value":"--flag","displayName":"bad"}]}}}`

func TestModels(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	bin := filepath.Join(dir, "claude")
	script := func(version, answer string) {
		s := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = --version ]; then echo '%s (Claude Code)'; exit 0; fi\necho \"$@\" > %q\nread -r line\necho \"$line\" >> %q\necho 'not json'\n%s\ncat >> %q\n",
			version, log, log, answer, log)
		if err := os.WriteFile(bin, []byte(s), 0o700); err != nil {
			t.Fatal(err)
		}
	}
	env := []string{"PATH=/usr/bin:/bin"}
	list := func() ([]executor.Model, error) {
		return Models(context.Background(), bin, env, filepath.Join(dir, "empty"))
	}
	script(MinVersion, "echo '"+strings.ReplaceAll(initModels, "\n", "")+"'")
	got, err := list()
	if err != nil {
		t.Fatal(err)
	}
	three := []executor.Effort{{ID: "low"}, {ID: "high"}, {ID: "max"}}
	want := []executor.Model{
		{ID: "", Name: "Opus 5.6", Description: "Opus 5.6", Default: true, Efforts: three},
		{ID: "opus", Name: "Opus 5.6", Description: "Complex work", Efforts: three},
		{ID: "claude-haiku-4-5-20251001", Name: "Haiku 4.5", Description: "Fast"},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("%+v", got)
	}
	b, _ := os.ReadFile(log)
	lines := strings.Split(strings.TrimSpace(string(b)), "\n")
	if len(lines) != 2 || !strings.Contains(lines[0], "--setting-sources project") || !strings.Contains(lines[1], `"subtype":"initialize"`) {
		t.Fatalf("Claude Code got %q: only initialize goes in, never a message", lines)
	}
	script(MinVersion, "exit 1")
	if _, err := list(); err == nil {
		t.Error("no list, but no error")
	}
	script("1.0.0", "exit 1")
	if _, err := list(); err == nil {
		t.Error("an old version was asked")
	}
}

// The member's model and effort are the CLI's flags, and a model the
// account does not have is said as such.
func TestRunModel(t *testing.T) {
	fake := newFake(t, []step{{Out: initOK}, {Out: map[string]any{"type": "result", "subtype": "success", "is_error": true,
		"result": "There's an issue with the selected model (nope). It may not exist or you may not have access to it."}}}, MinVersion, "true")
	req := request(t)
	req.Model, req.Effort = "nope", "max"
	res, err := (&Executor{Bin: fake.bin, Logf: t.Logf}).Run(context.Background(), req, executor.Callbacks{})
	if err != nil || res.Outcome != executor.Failed || res.ErrorCode != CodeModel {
		t.Fatalf("%+v %v", res, err)
	}
	if args := fake.lines(t)[0]; !strings.Contains(args, `"--model","nope","--effort","max"`) {
		t.Errorf("args %s", args)
	}
	// A resumed session keeps its last model unless told: a member without
	// a model goes back to the default, a conversation is left alone.
	for _, c := range []struct {
		own           bool
		session, want string
	}{{true, "s", "--model default --resume s"}, {true, "", ""}, {false, "s", "--resume s"}} {
		req := request(t)
		req.OwnModel, req.SessionID = c.own, c.session
		l, err := newLayout(req)
		if err != nil {
			t.Fatal(err)
		}
		args := strings.Join(l.args(req), " ")
		if !strings.HasSuffix(args, c.want) || strings.Contains(args, "--model") != strings.Contains(c.want, "--model") {
			t.Errorf("%+v: args end in %q", c, args[max(0, len(args)-60):])
		}
	}
}
