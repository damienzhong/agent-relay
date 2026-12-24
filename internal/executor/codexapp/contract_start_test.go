package codexapp

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
)

func TestVersionGate(t *testing.T) {
	env := newTestEnv(t, executor.WorkspaceGit)
	f := newFake(t, "0.173.0")
	res, err := env.executor(f.bin).Run(context.Background(), env.request(""), executor.Callbacks{})
	if err != nil || res.Outcome != executor.Failed || res.NeedsOwner != executor.VersionUnverified || res.ErrorCode != CodeVersion {
		t.Fatalf("result %+v %v", res, err)
	}
	f.none(300 * time.Millisecond)

	res, err = env.executor(filepath.Join(env.root, "no-codex")).Run(context.Background(), env.request(""), executor.Callbacks{})
	if err != nil || res.NeedsOwner != executor.DependencyMissing || res.ErrorCode != CodeCodexMissing {
		t.Fatalf("missing binary: %+v %v", res, err)
	}
}

// Resolve reads the version of the real binary behind a symbolic link.
func TestResolveFollowsLinks(t *testing.T) {
	f := newFake(t, "0.174.0")
	link := filepath.Join(t.TempDir(), "codex")
	if err := os.Symlink(f.bin, link); err != nil {
		t.Fatal(err)
	}
	real, version, err := Resolve(link)
	want, _ := filepath.EvalSymlinks(f.bin)
	if err != nil || real != want || version != "0.174.0" || !Accepts(version) {
		t.Fatalf("Resolve = %q %q %v", real, version, err)
	}
}

// 0.174.0 及更新的都认，预发布版也算；更旧的、看不懂的不认。
func TestAccepts(t *testing.T) {
	for v, want := range map[string]bool{
		"0.174.0": true, "0.174.1": true, "0.177.4": true, "0.178.0-alpha.5": true, "0.180.0-alpha.5": true, "1.0.0": true,
		"0.173.9": false, "0.174.0-alpha.2": false, "0.99.0": false, "": false, "0.175": false, "0.175.x": false, "0.175.0-": false, "-1.0.0": false, "0.175.0.1": false,
	} {
		if Accepts(v) != want {
			t.Errorf("Accepts(%q) = %v", v, !want)
		}
	}
}

// Codex 更新后旧版本的文件夹没了：接着用 current 指向的那份；旧的还在、别处装的、current 也没有时，路径不变。
func TestCurrentAfterUpdate(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	st := filepath.Join(root, ".codex/packages/standalone")
	bin := func(v string) string { return filepath.Join(st, "releases", v+"-aarch64-apple-darwin", "bin", "codex") }
	put := func(v string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(bin(v)), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(bin(v), []byte("#!/bin/sh\necho codex-cli "+v+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	old := bin("0.177.4")
	if got := Current(old); got != old {
		t.Fatalf("nothing installed: %s", got)
	}
	put("0.177.4")
	put("0.180.0")
	if err := os.Symlink(filepath.Join(st, "releases", "0.180.0-aarch64-apple-darwin"), filepath.Join(st, "current")); err != nil {
		t.Fatal(err)
	}
	if got := Current(old); got != old {
		t.Fatalf("still there: %s", got)
	}
	if err := os.RemoveAll(filepath.Join(st, "releases", "0.177.4-aarch64-apple-darwin")); err != nil {
		t.Fatal(err)
	}
	if real, v, err := Resolve(old); err != nil || real != bin("0.180.0") || v != "0.180.0" {
		t.Fatalf("after the update: %s %s %v", real, v, err)
	}
	if other := filepath.Join(root, "gone", "codex"); Current(other) != other {
		t.Fatal("another path changed")
	}
}

// The process runs in the workspace with CodexEnv as its whole environment and
// gets the overrides; the prompt never goes into argv.
func TestProcessCwdEnvAndArgs(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("")
	p := h.f.next()
	h.begin(p)
	finish(t, h, p)
	if p.hello.Cwd != h.env.workspace {
		t.Errorf("cwd %s, want %s", p.hello.Cwd, h.env.workspace)
	}
	got := map[string]bool{}
	for _, kv := range p.hello.Env {
		name, _, _ := strings.Cut(kv, "=")
		got[name] = true
	}
	for _, kv := range h.env.request("").CodexEnv(h.env.codexHome) {
		name, _, _ := strings.Cut(kv, "=")
		if !got[name] {
			t.Errorf("env lacks %s", name)
		}
		delete(got, name)
	}
	delete(got, "AGENTRELAY_FAKE_CODEX") // set by the fake's wrapper script
	delete(got, "AGENTRELAY_FAKE_VERSION")
	delete(got, "PWD") // set by /bin/sh
	delete(got, "SHLVL")
	delete(got, "_")
	if len(got) > 0 {
		t.Errorf("extra environment %v", got)
	}
	if strings.Join(p.hello.Args[:3], " ") != "app-server --listen stdio://" {
		t.Errorf("args %q", p.hello.Args[:3])
	}
	o := strings.Join(p.overrides(), "\n")
	for _, want := range []string{`default_permissions="agentrelay"`, "permissions.agentrelay.network.enabled=true",
		"features.hooks=false", "features.plugins=false", "features.apps=false", "features.browser_use=false",
		"features.computer_use=false", "features.image_generation=false", "features.memories=false",
		"features.view_image=false", "allow_login_shell=false", `web_search="disabled"`,
		`"` + h.env.workspace + `/.codex"="read"`, `"` + h.env.inbox + `"="read"`, `"` + h.env.data + `"="deny"`,
		`"` + h.env.home + `/.ssh"="deny"`, `"` + h.env.workspace + `"="write"`} {
		if !strings.Contains(o, want) {
			t.Errorf("overrides lack %s", want)
		}
	}
	if strings.Contains(strings.Join(p.hello.Args, " "), "synthetic prompt") {
		t.Error("prompt in argv")
	}
}

// thread/start and turn/start carry no sandbox, and turn/start carries no
// model or effort unless Effort is set.
func TestThreadAndTurnParams(t *testing.T) {
	for _, effort := range []string{"", "low"} {
		h := newHarness(t, executor.WorkspaceGit)
		h.e.Effort = effort
		h.start("")
		p := h.f.next()
		h.opening(p, h.configResult())
		ts := p.expect("thread/start")
		p.reply(ts, string(h.basic.result(t, "thread/start", 0)))
		tu := p.expect("turn/start")
		p.reply(tu, string(h.basic.result(t, "turn/start", 0)))
		finish(t, h, p)
		var tp map[string]any
		json.Unmarshal(ts.Params, &tp)
		want := map[string]any{"cwd": h.env.workspace, "approvalPolicy": "untrusted", "approvalsReviewer": "user", "ephemeral": false, "serviceName": "agentrelay",
			"developerInstructions": executor.FileReturnInstructions}
		if !sameJSON(mustJSON(tp), mustJSON(want)) {
			t.Errorf("thread/start params %s", ts.Params)
		}
		var up map[string]any
		json.Unmarshal(tu.Params, &up)
		for _, k := range []string{"sandboxPolicy", "sandbox", "model", "approvalPolicy", "cwd"} {
			if _, ok := up[k]; ok {
				t.Errorf("turn/start has %s", k)
			}
		}
		if e, _ := up["effort"].(string); e != effort {
			t.Errorf("effort %q, want %q", e, effort)
		}
		input, _ := json.Marshal(up["input"])
		if !strings.Contains(string(input), `"text":"synthetic prompt"`) || up["threadId"] != "00000000-0000-0000-0000-000000000001" {
			t.Errorf("turn/start params %s", tu.Params)
		}
	}
}

// The owner's images go to turn/start as localImage input after the text
// (the view_image tool is off); an image outside the task's inbox is
// refused before app-server starts.
func TestLocalImageInput(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	req := h.env.request("")
	img1, img2 := filepath.Join(h.env.inbox, "7-1-photo.png"), filepath.Join(h.env.inbox, "7-2-scan.jpg")
	req.Images = []string{img1, img2}
	h.startReq(req)
	p := h.f.next()
	h.opening(p, h.configResult())
	p.reply(p.expect("thread/start"), string(h.basic.result(t, "thread/start", 0)))
	tu := p.expect("turn/start")
	p.reply(tu, string(h.basic.result(t, "turn/start", 0)))
	finish(t, h, p)
	var up struct {
		Input []map[string]any `json:"input"`
	}
	json.Unmarshal(tu.Params, &up)
	want := []map[string]any{
		{"type": "text", "text": "synthetic prompt", "text_elements": []any{}},
		{"type": "localImage", "path": img1},
		{"type": "localImage", "path": img2},
	}
	if !sameJSON(mustJSON(up.Input), mustJSON(want)) {
		t.Errorf("turn/start input %s", mustJSON(up.Input))
	}

	for _, bad := range []string{filepath.Join(h.env.root, "secret.png"), h.env.inbox + "/../2/x.png", "relative.png", h.env.inbox} {
		env := newTestEnv(t, executor.WorkspaceGit)
		f := newFake(t, "0.174.0")
		req := env.request("")
		req.Images = []string{bad}
		if _, err := env.executor(f.bin).Run(context.Background(), req, executor.Callbacks{}); err == nil {
			t.Errorf("image %q accepted", bad)
		}
		f.none(200 * time.Millisecond)
	}
}

func mustJSON(v any) json.RawMessage {
	b, _ := json.Marshal(v)
	return b
}

// thread/resume continues the recorded thread in a new process.
func TestResume(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	fx := loadFixture(t, "turn-resume", h.vars)
	h.start("00000000-0000-0000-0000-000000000001")
	p := h.f.next()
	h.opening(p, h.configResult())
	rs := p.expect("thread/resume")
	var rp map[string]any
	json.Unmarshal(rs.Params, &rp)
	want := map[string]any{"threadId": "00000000-0000-0000-0000-000000000001", "cwd": h.env.workspace, "approvalPolicy": "untrusted",
		"approvalsReviewer": "user", "excludeTurns": true, "developerInstructions": executor.FileReturnInstructions}
	if !sameJSON(mustJSON(rp), mustJSON(want)) {
		t.Errorf("thread/resume params %s", rs.Params)
	}
	p.reply(rs, string(fx.result(t, "thread/resume", 0)))
	p.reply(p.expect("turn/start"), string(fx.result(t, "turn/start", 0)))
	h.replay(p, fx)
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Succeeded || r.res.Reply != "probe note" || r.res.SessionID != "00000000-0000-0000-0000-000000000001" {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

func TestResumeFailure(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.start("00000000-0000-0000-0000-000000000009")
	p := h.f.next()
	h.opening(p, h.configResult())
	p.replyError(p.expect("thread/resume"), -32600, "thread not found")
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Failed || r.res.ErrorCode != CodeResume || r.res.NeedsOwner != "" {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
}

// A Started error (a lost claim) stops the process before any thread.
func TestStartedErrorStops(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	h.startErr = errors.New("claim lost")
	h.start("")
	p := h.f.next()
	h.opening(p, h.configResult())
	p.waitEOF()
	r := h.wait()
	if r.err == nil || r.err.Error() != "claim lost" {
		t.Fatalf("err %v", r.err)
	}
}

func TestNotLoggedIn(t *testing.T) {
	h := newHarness(t, executor.WorkspaceGit)
	unauth := loadFixture(t, "turn-unauth", h.vars)
	h.start("")
	p := h.f.next()
	p.reply(p.expect("initialize"), string(h.basic.result(t, "initialize", 0)))
	p.expect("initialized")
	p.reply(p.expect("config/read"), h.configResult())
	p.reply(p.expect("account/read"), string(unauth.result(t, "account/read", 0)))
	p.waitEOF()
	r := h.wait()
	if r.err != nil || r.res.Outcome != executor.Failed || r.res.NeedsOwner != executor.LoginExpired || r.res.ErrorCode != CodeNotLoggedIn {
		t.Fatalf("result %+v %v", r.res, r.err)
	}
	if len(h.started) != 0 {
		t.Error("Started was called")
	}
}
