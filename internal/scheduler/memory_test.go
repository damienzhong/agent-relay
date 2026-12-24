package scheduler

import (
	"context"
	"strings"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// 记忆与规矩：新会话的第一轮先带上记忆（回执记在这一轮上）；接着同一个会话的
// 下一轮不再带。「记住：……」在本机记下，不调用 AI。
func TestMemoryInNewSession(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	var rounds []int64
	f.s.cfg.Memory = func(_ context.Context, workspace string, round int64) string {
		rounds = append(rounds, round)
		return "以下是用户定的：\n\n## 规矩（用户定的，照着做）\n- 汇报先写结论"
	}
	seen := make(chan executor.Request, 2)
	f.exec[task.Codex].then(observe(seen, func(l *live) executor.Result { return done("好")(l) }))
	f.send(f.text(chatA, "整理一下周报"))
	req := <-seen
	if !strings.HasPrefix(req.Prompt, "以下是用户定的：") || !strings.HasSuffix(req.Prompt, "---\n\n整理一下周报") {
		t.Fatalf("first prompt %q", req.Prompt)
	}
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	if len(rounds) != 1 || rounds[0] != r {
		t.Fatalf("rounds %v", rounds)
	}
	f.exec[task.Codex].then(observe(seen, func(l *live) executor.Result { return done("好")(l) }))
	f.send(f.text(chatA, "再加一段"))
	if req := <-seen; req.Prompt != "再加一段" {
		t.Fatalf("second prompt %q", req.Prompt)
	}
	f.waitRound(f.lastRound(chatA), task.RoundDone)

	var said string
	f.s.cfg.Remember = func(_ context.Context, text, quote string) string { said = text + "|" + quote; return "记下了。" }
	f.send(f.text(chatA, "记住：汇报先写结论"))
	if said != "汇报先写结论|记住：汇报先写结论" || !strings.Contains(f.lastReply().Text, "记下了") {
		t.Fatalf("remember %q %+v", said, f.lastReply())
	}
}
