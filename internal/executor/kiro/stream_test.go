package kiro

import (
	"bytes"
	"strings"
	"testing"
)

func parse(t *testing.T, lines ...string) (*stream, []string, abort) {
	t.Helper()
	s := newStream()
	var steps []string
	var ab abort
	for _, l := range lines {
		if a := s.line([]byte(l), func(x string) { steps = append(steps, x) }); a != "" && ab == "" {
			ab = a
		}
	}
	return s, steps, ab
}

func update(u string) string {
	return `{"type":"sessionUpdate","data":{"sessionId":"sess_x","update":` + u + `}}`
}

// When kiro-cli marks finalText as truncated, the reply is the last agent
// message, assembled from its chunks.
func TestStreamTruncatedFinalText(t *testing.T) {
	long := strings.Repeat("长回复", 3000)
	s, _, _ := parse(t,
		update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"before the tool"}}`),
		update(`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"Run Command","kind":"execute","rawInput":{"command":"go test ./..."}}`),
		update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"`+long[:len(long)/2]+`"}}`),
		update(`{"sessionUpdate":"agent_thought_chunk","content":{"type":"text","text":"thinking"}}`),
		update(`{"sessionUpdate":"agent_message_chunk","content":{"type":"text","text":"`+long[len(long)/2:]+`"}}`),
		`{"type":"runFinished","data":{"sessionId":"sess_x","status":"success","stopReason":"end_turn","finalText":"长回复…","finalTextTruncated":true}}`,
	)
	if got := s.reply(); got != long {
		t.Fatalf("reply has %d bytes; want the whole last message (%d)", len(got), len(long))
	}
	s2, _, _ := parse(t, `{"type":"runFinished","data":{"status":"success","finalText":"short","finalTextTruncated":false}}`)
	if s2.reply() != "short" {
		t.Fatal(s2.reply())
	}
}

// The test result comes from the completed execute call; its command is
// taken from the tool_call when the update does not repeat it.
func TestStreamTestResultAndCredits(t *testing.T) {
	s, steps, ab := parse(t,
		lineStarted, lineSandbox,
		update(`{"sessionUpdate":"tool_call","toolCallId":"t1","title":"  Run   the\ntests ","kind":"execute","rawInput":{"command":"go vet ./... && go test ./..."}}`),
		update(`{"sessionUpdate":"tool_call_update","toolCallId":"t1","status":"completed","rawOutput":{"exitCode":1}}`),
		update(`{"sessionUpdate":"tool_call","toolCallId":"t2","title":"`+strings.Repeat("步", 200)+`","kind":"read"}`),
		`{"type":"metadata","data":{"meteringUsage":[{"value":0.5,"unit":"credit"},{"value":9,"unit":"other"}]}}`,
		`{"type":"metadata","data":{"meteringUsage":[{"value":0.25,"unit":"credit"}]}}`,
	)
	if ab != "" {
		t.Fatalf("abort %q", ab)
	}
	if s.test == nil || s.test.Command != "go test" || s.test.ExitCode != 1 {
		t.Fatalf("test %+v", s.test)
	}
	if s.credits != 0.75 {
		t.Fatalf("credits %v", s.credits)
	}
	if len(steps) != 2 || steps[0] != "Run the tests" || len([]rune(steps[1])) != stepRunes {
		t.Fatalf("steps %q", steps)
	}
}

// Lines over MaxLine still count as output, are skipped, and the lines
// after them are read.
func TestReadLinesLimit(t *testing.T) {
	in := "first\n" + strings.Repeat("x", MaxLine+10) + "\nlast"
	var got []string
	readLines(bytes.NewReader([]byte(in)), func(b []byte) { got = append(got, string(b)) })
	if len(got) != 3 || got[0] != "first" || got[1] != "" || got[2] != "last" {
		t.Fatalf("lines %d: %q %q", len(got), got[0], got[len(got)-1])
	}
}

// kiro-cli 3.10's answer when the account is past its overage limit (seen
// 2026-12-12) has a code of its own, with the everyday reason.
func TestQuotaExhaustedCode(t *testing.T) {
	e := &runError{Stage: "prompt", Message: "Internal error (code -32603): Encountered an error in the response stream: You have reached the limit for overages. (request_id: x)"}
	if got := errorCode(e); got != ErrQuotaExhausted || Reason(got) == "" {
		t.Fatalf("code %q", got)
	}
}
