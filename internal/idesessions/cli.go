package idesessions

import (
	"bufio"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

// Codex and Claude Code sessions (进入成员会话): the turns of a session a
// team member of either tool works in, read from the files the tool keeps
// (read only; nothing is sent). Codex keeps a thread as
// <CODEX_HOME>/sessions/YYYY/MM/DD/rollout-<time>-<id>.jsonl; Claude Code
// keeps a session as ~/.claude/projects/<cwd>/<id>.jsonl.

// cliIDRE is a session id as both tools write it (a UUID). Anything else
// is refused before it reaches a file pattern.
var cliIDRE = regexp.MustCompile(`^[0-9A-Za-z][0-9A-Za-z-]{7,63}$`)

// maxCLILine bounds one line of a session file (a longer one, like a
// tool output or the base instructions, is skipped).
const maxCLILine = 8 << 20

// CodexTurns are the turns of Codex thread id under the first of homes
// (CODEX_HOME folders) that holds it: what the owner (or AgentRelay) said,
// and the answer the turn ended with. ErrNoSession when none holds it.
func CodexTurns(homes []string, id string) ([]Turn, error) {
	if !cliIDRE.MatchString(id) {
		return nil, ErrNoSession
	}
	var paths []string
	for _, h := range homes {
		m, _ := filepath.Glob(filepath.Join(h, "sessions", "*", "*", "*", "rollout-*-"+id+".jsonl"))
		paths = append(paths, m...)
	}
	if len(paths) == 0 {
		return nil, ErrNoSession
	}
	sort.Strings(paths)
	var turns []Turn
	cur := -1
	err := eachLine(paths[len(paths)-1], func(line []byte) {
		var o struct {
			Type    string `json:"type"`
			Payload struct {
				Type    string          `json:"type"`
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
				Last    *string         `json:"last_agent_message"`
				Message string          `json:"message"`
			} `json:"payload"`
		}
		if json.Unmarshal(line, &o) != nil {
			return
		}
		p := o.Payload
		switch {
		case o.Type == "response_item" && p.Type == "message" && p.Role == "user":
			if t := codexUser(p.Content); t != "" {
				turns = append(turns, Turn{User: t})
				cur = len(turns) - 1
			}
		case o.Type == "response_item" && p.Type == "message" && p.Role == "assistant" && cur >= 0:
			if t := contentText(p.Content); t != "" {
				turns[cur].Assistant, turns[cur].Last = t, t
			}
		case o.Type == "event_msg" && p.Type == "task_complete" && cur >= 0 && p.Last != nil && strings.TrimSpace(*p.Last) != "":
			turns[cur].Last = strings.TrimSpace(*p.Last)
		}
	})
	return turns, err
}

// codexUser is the owner's words of a Codex user message: the parts that
// are not the context Codex adds itself (<environment_context>, images).
func codexUser(raw json.RawMessage) string {
	var parts []struct {
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var keep []string
	for _, p := range parts {
		if t := strings.TrimSpace(p.Text); t != "" && !strings.HasPrefix(t, "<") {
			keep = append(keep, t)
		}
	}
	return strings.Join(keep, "\n")
}

// ClaudeTurns are the turns of Claude Code session id in any project
// folder under claudeHome (~/.claude). Tool results and side chains are
// left out; the answer is the last text the assistant wrote before the
// next message of the owner. ErrNoSession when it is not there.
func ClaudeTurns(claudeHome, id string) ([]Turn, error) {
	if !cliIDRE.MatchString(id) {
		return nil, ErrNoSession
	}
	paths, _ := filepath.Glob(filepath.Join(claudeHome, "projects", "*", id+".jsonl"))
	if len(paths) == 0 {
		return nil, ErrNoSession
	}
	var turns []Turn
	cur := -1
	err := eachLine(paths[0], func(line []byte) {
		var o struct {
			Type      string `json:"type"`
			Sidechain bool   `json:"isSidechain"`
			Message   struct {
				Role    string          `json:"role"`
				Content json.RawMessage `json:"content"`
			} `json:"message"`
		}
		if json.Unmarshal(line, &o) != nil || o.Sidechain {
			return
		}
		switch o.Type {
		case "user":
			if t := claudeText(o.Message.Content); t != "" {
				turns = append(turns, Turn{User: t})
				cur = len(turns) - 1
			}
		case "assistant":
			if t := claudeText(o.Message.Content); t != "" && cur >= 0 {
				turns[cur].Last = t
				if turns[cur].Assistant != "" {
					turns[cur].Assistant += "\n\n"
				}
				turns[cur].Assistant += t
			}
		}
	})
	return turns, err
}

// claudeText is the text of a Claude Code message: a string, or its text
// parts (a user message that only carries tool results has none).
func claudeText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return strings.TrimSpace(s)
	}
	var parts []struct {
		Type string `json:"type"`
		Text string `json:"text"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return ""
	}
	var keep []string
	for _, p := range parts {
		if p.Type == "text" && strings.TrimSpace(p.Text) != "" {
			keep = append(keep, strings.TrimSpace(p.Text))
		}
	}
	return strings.Join(keep, "\n")
}

// eachLine calls f with every line of path not longer than maxCLILine.
func eachLine(path string, f func([]byte)) error {
	file, err := os.Open(path)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNoSession
		}
		return err
	}
	defer file.Close()
	r := bufio.NewReaderSize(file, 64<<10)
	var buf []byte
	long := false
	for {
		chunk, prefix, err := r.ReadLine()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		if !long {
			buf = append(buf, chunk...)
			long = len(buf) > maxCLILine
		}
		if prefix {
			continue
		}
		if !long {
			f(buf)
		}
		buf, long = buf[:0], false
	}
}
