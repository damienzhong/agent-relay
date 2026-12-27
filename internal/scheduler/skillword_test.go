package scheduler

import (
	"context"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

// 「/名字」：是开着的 skill 就原样交给 AI，在卡片上回复的接着那个任务；不是的照旧回帮助。
func TestSkillWord(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	f.s.cfg.Skill = func(_ context.Context, word string) bool { return word == "/architect" }
	seen := make(chan executor.Request, 1)
	say := func() {
		f.exec[task.Codex].then(observe(seen, func(l *live) executor.Result { return done("好")(l) }))
	}
	say()
	f.send(f.text(chatA, " /architect 重做登录"))
	if req := <-seen; req.Prompt != "/architect 重做登录" {
		t.Fatalf("prompt %q", req.Prompt)
	}
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	say()
	f.send(f.quoting(chatA, f.cardOf(r), "/architect 再来"))
	if req := <-seen; req.Prompt != "/architect 再来" {
		t.Fatalf("prompt %q", req.Prompt)
	}
	f.waitRound(f.lastRound(chatA), task.RoundDone)
	if f.taskOf(f.lastRound(chatA)).ID != f.taskOf(r).ID {
		t.Error("a reply to the card started another task")
	}
	rounds := f.rounds()
	f.send(f.text(chatA, "/archi 重做登录"))
	if f.rounds() != rounds || f.lastReply().Kind != ReplyUnknown {
		t.Errorf("%d rounds, reply %+v", f.rounds(), f.lastReply())
	}
}
