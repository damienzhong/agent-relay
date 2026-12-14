package kiro

import (
	"encoding/json"
	"strings"
	"sync"
	"unicode/utf8"

	"agentrelay/internal/executor"
	"agentrelay/internal/redact"
)

// MaxLine is the longest stream-json line parsed. Longer lines (a tool
// result with a whole large file) still count as output but are skipped.
const MaxLine = 8 << 20

// maxReply bounds the reply assembled from agent_message_chunk events.
const maxReply = 4 << 20

// stepRunes bounds a progress step taken from a tool call title.
const stepRunes = 120

// event is one stream-json line of kiro-cli 3.8.2 (testdata/*.jsonl).
type event struct {
	Type string          `json:"type"`
	Data json.RawMessage `json:"data"`
}

type runStarted struct {
	Engine string `json:"engine"`
}

type sandboxStatus struct {
	Status  string `json:"status"`
	Backend string `json:"backend"`
}

type sessionUpdate struct {
	SessionID string `json:"sessionId"`
	Update    struct {
		Kind       string `json:"sessionUpdate"`
		ToolCallID string `json:"toolCallId"`
		Title      string `json:"title"`
		ToolKind   string `json:"kind"`
		Status     string `json:"status"`
		RawInput   struct {
			Command string `json:"command"`
			Path    string `json:"path"`
		} `json:"rawInput"`
		RawOutput struct {
			ExitCode *int `json:"exitCode"`
		} `json:"rawOutput"`
		Content json.RawMessage `json:"content"`
	} `json:"update"`
}

type runFinished struct {
	SessionID          string `json:"sessionId"`
	Status             string `json:"status"`
	StopReason         string `json:"stopReason"`
	FinalText          string `json:"finalText"`
	FinalTextTruncated bool   `json:"finalTextTruncated"`
}

type runError struct {
	SessionID string `json:"sessionId"`
	Stage     string `json:"stage"`
	ErrorType string `json:"errorType"`
	Message   string `json:"message"`
}

type metadata struct {
	SessionID     string   `json:"sessionId"`
	ContextPct    *float64 `json:"contextUsagePercentage"`
	MeteringUsage []struct {
		Value float64 `json:"value"`
		Unit  string  `json:"unit"`
	} `json:"meteringUsage"`
}

// stream is the state read from one run's stdout.
type stream struct {
	mu sync.Mutex

	engine     string
	sandboxN   int  // sandboxStatus events seen
	sandboxBad bool // one of them was not active seatbelt
	// full: the run has the owner's 完全权限, so kiro-cli's sandbox is off
	// on purpose and its status is not checked.
	full       bool
	sandboxNow chan struct{}

	sessionID string
	fresh     string       // a session ID not yet reported to session
	session   func(string) // Callbacks.OnSession; nil reports nothing
	finished  *runFinished
	failed    *runError
	credits   float64
	ctxPct    *float64 // the last contextUsagePercentage
	test      *executor.TestResult

	commands map[string]string // toolCallId → command of execute calls
	message  strings.Builder   // agent message since the last tool call
}

func newStream() *stream {
	return &stream{sandboxNow: make(chan struct{}), commands: map[string]string{}}
}

// abort says why the run must be stopped at once, "" when it may go on.
type abort string

// line parses one line. step is called with each new progress step,
// outside the lock.
func (s *stream) line(b []byte, step func(string)) abort {
	a, t := s.parse(b)
	if t != "" && step != nil {
		step(t)
	}
	s.mu.Lock()
	id := s.fresh
	s.fresh = ""
	s.mu.Unlock()
	if id != "" && s.session != nil {
		s.session(id)
	}
	return a
}

// parse parses one line and returns the abort reason and the progress
// step it carries, if any.
func (s *stream) parse(b []byte) (abort, string) {
	var e event
	if json.Unmarshal(b, &e) != nil {
		return "", ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	switch e.Type {
	case "runStarted":
		var d runStarted
		json.Unmarshal(e.Data, &d)
		s.engine = d.Engine
		if d.Engine != "v3" {
			return ErrEngine, ""
		}
	case "sandboxStatus":
		var d sandboxStatus
		json.Unmarshal(e.Data, &d)
		if s.sandboxN == 0 {
			defer close(s.sandboxNow)
		}
		s.sandboxN++
		if !s.full && (d.Status != "active" || d.Backend != "seatbelt") {
			s.sandboxBad = true
			return ErrSandboxInactive, ""
		}
	case "sessionUpdate":
		var d sessionUpdate
		if json.Unmarshal(e.Data, &d) != nil {
			return "", ""
		}
		s.noteSession(d.SessionID)
		u := d.Update
		switch u.Kind {
		case "tool_call":
			s.message.Reset()
			if u.ToolKind == "execute" && u.RawInput.Command != "" {
				s.commands[u.ToolCallID] = u.RawInput.Command
			}
			return "", toolStep(u.Title, u.ToolKind, u.RawInput.Command, u.RawInput.Path)
		case "tool_call_update":
			if u.RawOutput.ExitCode == nil || (u.Status != "completed" && u.Status != "failed") {
				return "", ""
			}
			cmd := u.RawInput.Command
			if cmd == "" {
				cmd = s.commands[u.ToolCallID]
			}
			if cmd != "" {
				if t := executor.RecognizeTest(cmd, *u.RawOutput.ExitCode); t != nil {
					s.test = t
				}
			}
		case "agent_message_chunk":
			var c struct {
				Type string `json:"type"`
				Text string `json:"text"`
			}
			if json.Unmarshal(u.Content, &c) == nil && c.Type == "text" && s.message.Len()+len(c.Text) <= maxReply {
				s.message.WriteString(c.Text)
			}
		}
	case "runFinished":
		var d runFinished
		json.Unmarshal(e.Data, &d)
		s.noteSession(d.SessionID)
		s.finished = &d
	case "runError":
		var d runError
		json.Unmarshal(e.Data, &d)
		s.noteSession(d.SessionID)
		s.failed = &d
	case "metadata":
		var d metadata
		json.Unmarshal(e.Data, &d)
		s.noteSession(d.SessionID)
		if d.ContextPct != nil {
			v := *d.ContextPct
			s.ctxPct = &v
		}
		for _, m := range d.MeteringUsage {
			if m.Unit == "credit" {
				s.credits += m.Value
			}
		}
	}
	return "", ""
}

func (s *stream) noteSession(id string) {
	if id != "" && id != s.sessionID {
		s.sessionID, s.fresh = id, id
	}
}

// sandboxActive reports whether kiro-cli reported the sandbox and every
// report said active seatbelt.
func (s *stream) sandboxActive() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.full || s.sandboxN > 0 && !s.sandboxBad
}

// reply is the final reply: runFinished.finalText, or the last agent
// message when kiro-cli marked finalText as truncated and the message is
// longer.
func (s *stream) reply() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.finished == nil {
		return ""
	}
	r := s.finished.FinalText
	if s.finished.FinalTextTruncated && s.message.Len() > len(r) {
		r = s.message.String()
	}
	return r
}

// genericTitles are tool titles that say nothing of the call (kiro-cli
// 3.10 titles every command 「Run Command」).
var genericTitles = map[string]bool{"run command": true, "execute bash": true, "shell": true, "read file": true, "read files": true,
	"write file": true, "edit file": true, "create file": true, "fs_read": true, "fs_write": true, "execute_bash": true}

// stepCommandRunes bounds a command in a step.
const stepCommandRunes = 60

// toolStep is a tool call as a card step: a title that says what it does
// as it is; for a generic one the command (运行：…, credentials screened)
// or the file (读 / 改 and its last two path parts).
func toolStep(title, kind, command, path string) string {
	t := stepText(title)
	if t != "" && !genericTitles[strings.ToLower(t)] {
		return t
	}
	switch {
	case command != "":
		c := strings.Join(strings.Fields(redact.Screen(command)), " ")
		if r := []rune(c); len(r) > stepCommandRunes {
			c = string(r[:stepCommandRunes-1]) + "…"
		}
		return "运行：" + c
	case path != "":
		verb := "改 "
		if kind == "read" || strings.HasPrefix(strings.ToLower(t), "read") {
			verb = "读 "
		}
		return verb + shortPath(path)
	}
	return t
}

// shortPath is the last two parts of path.
func shortPath(path string) string {
	parts := strings.Split(strings.TrimRight(path, "/"), "/")
	if len(parts) > 2 {
		parts = parts[len(parts)-2:]
	}
	return stepText(strings.Join(parts, "/"))
}

// stepText makes a tool call title one short line.
func stepText(title string) string {
	t := strings.Join(strings.Fields(title), " ")
	if utf8.RuneCountInString(t) > stepRunes {
		r := []rune(t)
		t = string(r[:stepRunes-1]) + "…"
	}
	return t
}
