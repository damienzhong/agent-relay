package kiro

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/executor"
)

// AskAgent is the agent of Ask: no tools, no hooks, no MCP servers.
const AskAgent = "agentrelay-ask"

// AskTimeout bounds one Ask (design: the model choice gives up after 60 s).
const AskTimeout = 60 * time.Second

// Answer is what Ask got back.
type Answer struct {
	Text    string  // runFinished.finalText
	Credits float64 // meteringUsage with unit credit
}

// Ask runs one tool-less kiro-cli turn (the automatic model choice, R11.1):
// in its own temporary folder in the application data directory, with
// the dedicated KIRO_HOME and an agent without tools, so it can only
// answer. The session it made is deleted afterwards, so it never shows in
// the session list. model and effort may be empty for the defaults.
func (e *Executor) Ask(ctx context.Context, env executor.Env, prompt, model, effort string) (Answer, error) {
	if !filepath.IsAbs(env.DataDir) || e.KiroHome == "" {
		return Answer{}, errors.New("kiro: ask needs the data directory and KIRO_HOME")
	}
	if (model != "" && !plainValue.MatchString(model)) || (effort != "" && !effortRE.MatchString(effort)) {
		return Answer{}, errors.New("kiro: bad model or effort")
	}
	path, err := filepath.EvalSymlinks(e.Bin)
	if err != nil {
		return Answer{}, err
	}
	if err := writeAskAgent(e.KiroHome); err != nil {
		return Answer{}, err
	}
	base := filepath.Join(env.DataDir, "route")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return Answer{}, err
	}
	dir, err := os.MkdirTemp(base, "ask-")
	if err != nil {
		return Answer{}, err
	}
	defer os.RemoveAll(dir)
	vars := executor.Request{Env: env}.KiroEnv(e.KiroHome, "")
	args := []string{"chat", "--no-interactive", "--agent", AskAgent, "--trust-tools=", "--output-format", "stream-json", "--wrap", "never"}
	if model != "" {
		args = append(args, "--model", model)
	}
	if effort != "" {
		args = append(args, "--effort", effort)
	}
	ctx, cancel := context.WithTimeout(ctx, AskTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Dir, cmd.Env = dir, vars
	cmd.Stdin = strings.NewReader(prompt)
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	runErr := cmd.Run()
	ans, session := readAnswer(out.Bytes())
	if session != "" && plainValue.MatchString(session) {
		dctx, dcancel := context.WithTimeout(context.WithoutCancel(ctx), 30*time.Second)
		del := exec.CommandContext(dctx, path, "chat", "--delete-session", session)
		del.Dir, del.Env = dir, vars
		_ = del.Run()
		dcancel()
	}
	if ctx.Err() != nil {
		return ans, ctx.Err()
	}
	if strings.TrimSpace(ans.Text) == "" {
		if runErr != nil {
			return ans, errors.New("kiro: ask: kiro-cli failed")
		}
		return ans, errors.New("kiro: ask: no answer")
	}
	return ans, nil
}

// readAnswer reads the final text, the credits and the session from
// stream-json.
func readAnswer(b []byte) (Answer, string) {
	var a Answer
	var session string
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 0, 64<<10), 8<<20)
	for sc.Scan() {
		var ev event
		if json.Unmarshal(sc.Bytes(), &ev) != nil {
			continue
		}
		var d struct {
			SessionID string `json:"sessionId"`
			FinalText string `json:"finalText"`
			Metering  []struct {
				Value float64 `json:"value"`
				Unit  string  `json:"unit"`
			} `json:"meteringUsage"`
		}
		json.Unmarshal(ev.Data, &d)
		if session == "" {
			session = d.SessionID
		}
		switch ev.Type {
		case "runFinished":
			a.Text = d.FinalText
		case "metadata":
			for _, m := range d.Metering {
				if m.Unit == "credit" {
					a.Credits += m.Value
				}
			}
		}
	}
	return a, session
}

func writeAskAgent(kiroHome string) error {
	b, _ := json.MarshalIndent(map[string]any{
		"name": AskAgent, "description": "AgentRelay: answers only, no tools", "prompt": "",
		"tools": []string{}, "allowedTools": []string{}, "includeMcpJson": false, "includePowers": false,
		"mcpServers": map[string]any{}, "hooks": []any{},
	}, "", "  ")
	dir := filepath.Join(kiroHome, "agents")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	return os.WriteFile(filepath.Join(dir, AskAgent+".json"), b, 0o600)
}

// ListModels is `kiro-cli chat --list-models --format json` with the
// dedicated KIRO_HOME: the model IDs and the default one.
func (e *Executor) ListModels(ctx context.Context, env executor.Env) (ids []string, def string, err error) {
	path, err := filepath.EvalSymlinks(e.Bin)
	if err != nil {
		return nil, "", err
	}
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, path, "chat", "--list-models", "--format", "json")
	cmd.Dir, cmd.Env = env.Home, executor.Request{Env: env}.KiroEnv(e.KiroHome, "")
	out, err := cmd.Output()
	if err != nil {
		return nil, "", errors.New("kiro: --list-models failed")
	}
	var d struct {
		Models []struct {
			ID string `json:"model_id"`
		} `json:"models"`
		Default string `json:"default_model"`
	}
	if json.Unmarshal(out, &d) != nil {
		return nil, "", errors.New("kiro: --list-models did not print JSON")
	}
	for _, m := range d.Models {
		if plainValue.MatchString(m.ID) {
			ids = append(ids, m.ID)
		}
	}
	return ids, d.Default, nil
}
