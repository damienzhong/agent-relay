package kiro

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/guard"
)

// The test binary stands in for kiro-cli and for `agentrelay guard`: the
// executor runs it as kiro-cli (Bin), and the hook command in the agent
// configuration runs it as `agentrelay guard` (it is the guard service's
// Executable). Both only get the environment the executor builds, so the
// fake reads its script from $KIRO_HOME/fake.json.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 {
		switch os.Args[1] {
		case "guard":
			os.Exit(guard.Main(os.Stdin, os.Stderr, os.Getenv))
		case "--version", "whoami", "chat":
			os.Exit(fakeKiro(os.Args[1:]))
		}
	}
	os.Exit(m.Run())
}

// fakeScript is what the fake kiro-cli does.
type fakeScript struct {
	Version    string            `json:"version"`
	WhoamiExit int               `json:"whoami_exit"`
	Stream     string            `json:"stream"` // fixture file
	Vars       map[string]string `json:"vars"`   // placeholder → value
	// Hooks run the agent's hook command before printing line Before.
	Hooks  []fakeHook `json:"hooks"`
	Stderr []string   `json:"stderr"`
	// Block keeps the process alive after the stream until it is killed.
	Block bool   `json:"block"`
	Exit  int    `json:"exit"`
	Log   string `json:"log"` // where to append fakeRecord lines
	// Models is what `chat --list-models` prints (ModelsExit: its exit).
	Models     []string `json:"models"`
	ModelsExit int      `json:"models_exit"`
}

type fakeHook struct {
	Before int             `json:"before"`
	Input  json.RawMessage `json:"input"`
}

// fakeRecord is one thing the fake saw.
type fakeRecord struct {
	Args       []string `json:"args,omitempty"`
	Prompt     string   `json:"prompt,omitempty"`
	Env        []string `json:"env,omitempty"`
	Cwd        string   `json:"cwd,omitempty"`
	HookExit   *int     `json:"hook_exit,omitempty"`
	HookStderr string   `json:"hook_stderr,omitempty"`
}

func fakeKiro(args []string) int {
	b, err := os.ReadFile(filepath.Join(os.Getenv("KIRO_HOME"), "fake.json"))
	if err != nil {
		fmt.Fprintln(os.Stderr, "fake kiro-cli: no script:", err)
		return 97
	}
	var s fakeScript
	if err := json.Unmarshal(b, &s); err != nil {
		return 98
	}
	logRec := func(r fakeRecord) {
		f, err := os.OpenFile(s.Log, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
		if err != nil {
			return
		}
		defer f.Close()
		json.NewEncoder(f).Encode(r)
	}
	switch args[0] {
	case "--version":
		fmt.Println(s.Version)
		return 0
	case "whoami":
		logRec(fakeRecord{Args: args})
		return s.WhoamiExit
	}
	if len(args) > 1 && args[1] == "--list-models" {
		logRec(fakeRecord{Args: args, Env: os.Environ()})
		var ms []map[string]string
		for _, m := range s.Models {
			ms = append(ms, map[string]string{"model_id": m})
		}
		json.NewEncoder(os.Stdout).Encode(map[string]any{"models": ms, "default_model": "auto"})
		return s.ModelsExit
	}
	prompt, _ := io.ReadAll(os.Stdin)
	cwd, _ := os.Getwd()
	logRec(fakeRecord{Args: args, Prompt: string(prompt), Env: os.Environ(), Cwd: cwd})
	for _, l := range s.Stderr {
		fmt.Fprintln(os.Stderr, l)
	}
	agent := ""
	for i, a := range args {
		if a == "--agent" && i+1 < len(args) {
			agent = args[i+1]
		}
	}
	hookCmd := ""
	if b, err := os.ReadFile(filepath.Join(os.Getenv("KIRO_HOME"), "agents", agent+".json")); err == nil {
		hookCmd, _ = hookCommandOf(b)
	}
	var lines []string
	if s.Stream != "" {
		raw, err := os.ReadFile(s.Stream)
		if err != nil {
			return 96
		}
		text := string(raw)
		for k, v := range s.Vars {
			text = strings.ReplaceAll(text, k, v)
		}
		lines = strings.Split(strings.TrimRight(text, "\n"), "\n")
	}
	for i := 0; i <= len(lines); i++ {
		for _, h := range s.Hooks {
			if h.Before == i {
				code, stderr := runHook(hookCmd, h.Input, s.Vars)
				logRec(fakeRecord{HookExit: &code, HookStderr: stderr})
			}
		}
		if i < len(lines) {
			fmt.Println(lines[i])
		}
	}
	if s.Block {
		time.Sleep(time.Hour)
	}
	return s.Exit
}

// runHook runs the hook command as kiro-cli does: /bin/sh -c, input on
// stdin, kiro-cli's environment.
func runHook(cmdline string, input json.RawMessage, vars map[string]string) (int, string) {
	in := string(input)
	for k, v := range vars {
		in = strings.ReplaceAll(in, k, v)
	}
	cmd := exec.Command("/bin/sh", "-c", cmdline)
	cmd.Stdin = strings.NewReader(in)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	cmd.Run()
	return cmd.ProcessState.ExitCode(), strings.TrimSpace(stderr.String())
}

// readRecords returns what the fake logged.
func readRecords(t *testing.T, path string) []fakeRecord {
	t.Helper()
	b, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var out []fakeRecord
	dec := json.NewDecoder(bytes.NewReader(b))
	for dec.More() {
		var r fakeRecord
		if err := dec.Decode(&r); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	return out
}
