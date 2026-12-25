package claude

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"agentrelay/internal/executor"
)

// modelsTimeout bounds one Models call with its process.
const modelsTimeout = 30 * time.Second

// Models asks Claude Code which models the owner's account can use and the
// efforts each takes. It is the answer to the SDK's initialize request: no
// message is sent, so no model runs and no session is made. Like a run it
// reads no settings of the owner's (--setting-sources project, in dir, which
// is not a project), so the entry with the ID "" says what a run without a
// model really uses, not what the owner's terminal does.
func Models(ctx context.Context, bin string, env []string, dir string) ([]executor.Model, error) {
	real, version, err := Resolve(bin, env)
	if err != nil {
		return nil, err
	}
	if !Accepts(version) {
		return nil, fmt.Errorf("claude: Claude Code %s is not in the accepted range", version)
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, modelsTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, real, "-p", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose",
		"--tools", "", "--strict-mcp-config", "--disable-slash-commands", "--setting-sources", "project",
		"--settings", `{"disableAllHooks":true}`)
	cmd.Dir, cmd.Env, cmd.WaitDelay = dir, env, 5*time.Second
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	defer func() {
		in.Close()
		cancel()
		_ = cmd.Wait()
	}()
	if _, err := in.Write([]byte(`{"type":"control_request","request_id":"agentrelay-models","request":{"subtype":"initialize"}}` + "\n")); err != nil {
		return nil, err
	}
	sc := bufio.NewScanner(out)
	sc.Buffer(make([]byte, 1<<20), 64<<20)
	for sc.Scan() {
		var l struct {
			Type     string `json:"type"`
			Response struct {
				Subtype   string          `json:"subtype"`
				RequestID string          `json:"request_id"`
				Response  json.RawMessage `json:"response"`
			} `json:"response"`
		}
		if json.Unmarshal(bytes.TrimSpace(sc.Bytes()), &l) != nil || l.Type != "control_response" || l.Response.RequestID != "agentrelay-models" {
			continue
		}
		if l.Response.Subtype != "success" {
			return nil, errors.New("claude: initialize was refused")
		}
		return parseModels(l.Response.Response)
	}
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	return nil, errors.New("claude: ended without its model list")
}

// parseModels reads the models of an initialize response. Its entry
// "default" becomes the one with the ID "".
func parseModels(raw json.RawMessage) ([]executor.Model, error) {
	var res struct {
		Models []struct {
			Value       string   `json:"value"`
			Resolved    string   `json:"resolvedModel"`
			DisplayName string   `json:"displayName"`
			Description string   `json:"description"`
			Efforts     []string `json:"supportedEffortLevels"`
		} `json:"models"`
	}
	if err := json.Unmarshal(raw, &res); err != nil {
		return nil, fmt.Errorf("claude: the model list: %w", err)
	}
	var out []executor.Model
	names := map[string]string{} // resolved model → its own name
	for _, d := range res.Models {
		m := executor.Model{ID: d.Value, Name: d.DisplayName, Description: d.Description}
		for _, e := range d.Efforts {
			if executor.ValidEffort(e) {
				m.Efforts = append(m.Efforts, executor.Effort{ID: e})
			}
		}
		if d.Value == "default" {
			m.ID, m.Default, m.Name = "", true, d.Resolved
		} else if !executor.ValidModel(d.Value) {
			continue
		} else if names[d.Resolved] == "" {
			names[d.Resolved] = d.DisplayName
		}
		if m.Name == "" {
			m.Name = d.Value
		}
		out = append(out, m)
	}
	if len(out) == 0 {
		return nil, errors.New("claude: no models in the initialize response")
	}
	for i, m := range out {
		if n := names[m.Name]; m.Default && n != "" {
			out[i].Name = strings.TrimSpace(n) // "Opus 5.6", not its full ID
		}
	}
	return out, nil
}
