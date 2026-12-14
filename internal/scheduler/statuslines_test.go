package scheduler

import (
	"context"
	"testing"

	"agentrelay/internal/task"
)

// /status carries the daily status's facts (StatusLines) in its Text.
func TestStatusCarriesStatusLines(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.s.cfg.StatusLines = func(context.Context) string { return "**代理**：开着（127.0.0.1:7890）" }
	f.send(f.text(chatA, "/status"))
	r := f.lastReply()
	checkf(t, r.Kind == ReplyStatus && r.Status != nil && r.Text == "**代理**：开着（127.0.0.1:7890）", "reply %+v", r)
}
