package claude

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/executor"
)

// AskTimeout bounds one Ask.
const AskTimeout = 60 * time.Second

// Ask runs one tool-less Claude Code turn in dir, an empty folder of
// AgentRelay's own: no tools, no MCP servers, none of the owner's settings
// and no session kept, so it can only answer. An empty model is the
// account's default.
func Ask(ctx context.Context, bin string, env executor.Env, dir, prompt, model, effort string) (executor.Answer, error) {
	if model != "" && !executor.ValidModel(model) || effort != "" && !executor.ValidEffort(effort) {
		return executor.Answer{}, errors.New("claude: bad model or effort")
	}
	vars := executor.Request{Env: env}.ClaudeEnv()
	path, version, err := Resolve(bin, vars)
	if err != nil {
		return executor.Answer{}, err
	}
	if !Accepts(version) {
		return executor.Answer{}, fmt.Errorf("claude: Claude Code %s is not in the accepted range", version)
	}
	args := []string{"-p", "--output-format", "json", "--tools", "", "--strict-mcp-config", "--disable-slash-commands",
		"--setting-sources", "project", "--settings", `{"disableAllHooks":true}`, "--restricted", "--no-session-persistence"}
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
	cmd.Stdin = strings.NewReader(prompt) // never in argv
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 5 * time.Second
	var out bytes.Buffer
	cmd.Stdout = &out
	runErr := cmd.Run()
	if ctx.Err() != nil {
		return executor.Answer{}, ctx.Err()
	}
	var res struct {
		Subtype string `json:"subtype"`
		IsError bool   `json:"is_error"`
		Status  int    `json:"api_error_status"`
		Result  string `json:"result"`
		Usage   struct {
			Input       int64 `json:"input_tokens"`
			CacheCreate int64 `json:"cache_creation_input_tokens"`
			CacheRead   int64 `json:"cache_read_input_tokens"`
			Output      int64 `json:"output_tokens"`
		} `json:"usage"`
	}
	if json.Unmarshal(bytes.TrimSpace(out.Bytes()), &res) != nil {
		if runErr != nil {
			return executor.Answer{}, fmt.Errorf("claude: ask: %w", runErr)
		}
		return executor.Answer{}, errors.New("claude: ask: the answer is not JSON")
	}
	u := res.Usage
	ans := executor.Answer{Text: res.Result, TokensIn: u.Input + u.CacheCreate + u.CacheRead, TokensOut: u.Output}
	if res.IsError {
		// The text can name the account or its limits: only the kind.
		return executor.Answer{TokensIn: ans.TokensIn, TokensOut: ans.TokensOut}, fmt.Errorf("claude: ask: %s, status %d", res.Subtype, res.Status)
	}
	if strings.TrimSpace(ans.Text) == "" {
		return ans, errors.New("claude: ask: no answer")
	}
	return ans, nil
}
