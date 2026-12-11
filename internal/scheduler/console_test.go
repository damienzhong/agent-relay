package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// Guard (控制台「等你确认」): 同意 in the console works like the chat's
// button for both executors: the round goes on, the approval card says it
// was decided on the Mac, and the chat's later button changes nothing.
func TestDecideConsole(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			f.exec[ex].then(ask(askInstall))
			f.send(f.text(chatA, "加个依赖"))
			f.started(ex)
			round := f.lastRound(chatA)
			a := f.pendingApproval(f.taskOf(round).ID)
			d, err := f.s.DecideConsole(f.ctx, a.ID, true)
			if err != nil || !d.Applied || d.State != task.Approved {
				t.Fatalf("console decision %+v %v", d, err)
			}
			if ex == task.Kiro {
				f.started(task.Kiro)
			}
			f.waitRound(round, task.RoundDone)
			card := f.approvalCardOf(a.ID)
			if card.State != task.Approved || card.Via != task.ViaConsole {
				t.Fatalf("approval card %+v", card)
			}
			again, err := f.s.DecideConsole(f.ctx, a.ID, false)
			if err != nil || again.Applied || again.State != task.Approved {
				t.Fatalf("second console decision %+v %v", again, err)
			}
			f.approve(chatA, a, false)
			if got, _ := f.store.Approval(f.ctx, a.ID); got.State != task.Approved || got.Via != task.ViaConsole {
				t.Fatalf("after the chat's button %+v", got)
			}
		})
	}
}

func TestStopConsole(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	held := f.startHeld(chatA, task.Codex, "long job")
	if err := f.s.StopConsole(f.ctx, held.ID); err != nil {
		t.Fatal(err)
	}
	f.waitRound(held.LatestRoundID, task.RoundNotDone+"/"+task.ReasonCancelled)
}
