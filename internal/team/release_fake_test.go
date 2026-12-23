package team

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The fake release program of the tests (a stand-in, never part of the
// product): the test binary itself, run under the name fake-release. It
// keeps its platform (main branch, version live, builds) in
// <program>.json and appends every call to <program>.log, so a test can
// count each action's real calls.

type fakePlatform struct {
	MainHead   string            `json:"main_head"`
	Live       *Build            `json:"live"`
	Build      *Build            `json:"build"`
	Previous   *Build            `json:"previous"`
	Compatible *bool             `json:"compatible"`
	Modes      map[string]string `json:"modes"`  // action → ok, fail, hang, lost, unknown, big, exit, bad, partial
	Status     string            `json:"status"` // the answer to status for a request not known: unknown or not_run
	Done       map[string]bool   `json:"done"`   // requests carried out
	Checks     []VerifyCheck     `json:"checks"`
	Secret     string            `json:"secret"` // written to stderr
	// Tag and Items: what plan offers (none: the old protocol); WrongTag
	// makes merge report another tag. Tagged and Deployed: what the
	// requests asked for.
	Tag      string        `json:"tag"`
	Items    []ReleaseItem `json:"items"`
	WrongTag bool          `json:"wrong_tag"`
	Tagged   string        `json:"tagged"`
	Deployed []string      `json:"deployed"`
}

func TestMain(m *testing.M) {
	if filepath.Base(os.Args[0]) == "fake-release" {
		os.Exit(fakeRelease())
	}
	os.Exit(m.Run())
}

func fakeRelease() int {
	prog, _ := os.Executable()
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: fake-release <action>")
		return 2
	}
	action := os.Args[1]
	in, _ := io.ReadAll(os.Stdin)
	var req releaseReq
	_ = json.Unmarshal(in, &req)
	stateFile := prog + ".json"
	var p fakePlatform
	b, _ := os.ReadFile(stateFile)
	_ = json.Unmarshal(b, &p)
	if p.Done == nil {
		p.Done = map[string]bool{}
	}
	f, _ := os.OpenFile(prog+".log", os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	fmt.Fprintf(f, "%s %s %s\n", action, req.Request, string(in))
	f.Close()
	if p.Secret != "" {
		fmt.Fprintf(os.Stderr, "token=%s at %s\n", p.Secret, prog)
	}
	save := func() { b, _ := json.Marshal(p); _ = os.WriteFile(stateFile, b, 0o600) }
	out := func(a releaseAns) int { b, _ := json.Marshal(a); os.Stdout.Write(b); return 0 }
	mode := p.Modes[action]
	switch mode {
	case "hang":
		time.Sleep(20 * time.Second)
		return 0
	case "exit":
		return 3
	case "big":
		os.Stdout.Write([]byte(strings.Repeat("x", MaxReleaseOut+10)))
		return 0
	case "bad":
		os.Stdout.Write([]byte("; rm -rf / && echo $(whoami) ../../etc/passwd"))
		return 0
	}
	t := true
	switch action {
	case "plan":
		return out(releaseAns{OK: true, State: "done", MainHead: p.MainHead, Live: p.Live, Build: p.Build, Previous: p.Previous, Compatible: p.Compatible,
			Impact: "全部用户", Verify: "上线后验证 5 分钟：版本、入口、权限和记账服务", Recover: "可恢复上一个应用版本；已发邀请和新增账目会保留", Tag: p.Tag, Items: p.Items})
	case "status":
		if p.Done[req.Of] {
			a := releaseAns{OK: true, State: "done", MainHead: p.MainHead, Live: p.Live, Effective: &t}
			if strings.HasSuffix(req.Of, "-V") {
				a.Checks, a.Window = p.Checks, "12:56–13:01"
			}
			return out(a)
		}
		st := p.Status
		if st == "" {
			st = "unknown"
		}
		return out(releaseAns{OK: false, State: st})
	case "merge", "deploy", "rollback", "verify":
		if mode == "fail" {
			return out(releaseAns{OK: false, State: "failed", Message: action + " 被平台拒绝"})
		}
		if mode == "unknown" {
			return out(releaseAns{OK: false, State: "unknown"})
		}
		switch action {
		case "merge":
			if req.Expect["main_head"] != p.MainHead {
				return out(releaseAns{OK: false, State: "failed", Message: "main moved"})
			}
			p.MainHead = req.Commit
			p.Tagged = req.Tag
			if p.WrongTag {
				p.Tagged = "v0.0.0"
			}
		case "deploy", "rollback":
			p.Live = req.Build
			if action == "deploy" {
				p.Deployed = req.Items
			}
		}
		p.Done[req.Request] = true
		save()
		if mode == "partial" {
			fmt.Fprintln(os.Stderr, action+" 进行到一半出错")
			return 1 // the change is in effect, the exit code says otherwise
		}
		if mode == "lost" {
			time.Sleep(20 * time.Second) // the receipt never comes
			return 0
		}
		a := releaseAns{OK: true, State: "done", MainHead: p.MainHead, Live: p.Live, Effective: &t}
		if action == "merge" {
			a.Tag = p.Tagged
		}
		if action == "verify" {
			a.Checks, a.Window = p.Checks, "12:56–13:01"
		}
		return out(a)
	}
	return 2
}

// fakeProgram puts the fake release program at a fresh path (a hard link
// of the test binary: a regular file, not a link) with platform p.
func fakeProgram(t *testing.T, p fakePlatform) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	prog := filepath.Join(dir, "fake-release")
	if err := os.Link(exe, prog); err != nil {
		b, err := os.ReadFile(exe)
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(prog, b, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	os.Chmod(prog, 0o755)
	setPlatform(t, prog, p)
	return prog
}

func setPlatform(t *testing.T, prog string, p fakePlatform) {
	t.Helper()
	b, _ := json.Marshal(p)
	if err := os.WriteFile(prog+".json", b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func platform(t *testing.T, prog string) fakePlatform {
	t.Helper()
	var p fakePlatform
	b, _ := os.ReadFile(prog + ".json")
	_ = json.Unmarshal(b, &p)
	return p
}

// calls counts the fake program's calls of action ("" all).
func calls(prog, action string) int {
	b, _ := os.ReadFile(prog + ".log")
	n := 0
	for _, l := range strings.Split(string(b), "\n") {
		if l != "" && (action == "" || strings.HasPrefix(l, action+" ")) {
			n++
		}
	}
	return n
}

// writes counts the fake program's write actions.
func writes(prog string) int {
	return calls(prog, "merge") + calls(prog, "deploy") + calls(prog, "verify") + calls(prog, "rollback")
}
