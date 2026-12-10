package scheduler

import (
	"testing"

	"agentrelay/internal/task"
)

// Guard (lark-bridge-alignment R1.4): when the owner approves, the round's
// old task card collapses (Moved) and a new task card under the approval
// card carries the rest of the round, its result included; a decline keeps
// the old card. Both executors.
func TestApprovedRoundMovesToANewCard(t *testing.T) {
	for _, ex := range []task.Executor{task.Kiro, task.Codex} {
		t.Run(string(ex), func(t *testing.T) {
			f := newFixture(t, "lark", ex)
			f.exec[ex].then(ask(askInstall))
			f.send(f.text(chatA, "加个依赖"))
			f.started(ex)
			round := f.lastRound(chatA)
			tk := f.taskOf(round)
			a := f.pendingApproval(tk.ID)
			old := f.count(`SELECT card_id FROM round WHERE id=?`, round)
			f.approve(chatA, a, true)
			if ex == task.Kiro {
				f.started(ex)
			}
			f.waitRound(round, task.RoundDone)
			f.eventually("the done card", func() bool {
				cs := f.rec.taskCards(round)
				return len(cs) > 0 && cs[len(cs)-1].State == CardDone
			})
			moved := f.count(`SELECT card_id FROM round WHERE id=?`, round)
			if moved == 0 || moved == old {
				t.Fatalf("round card %d, old %d", moved, old)
			}
			var sawMoved, sawNew bool
			var afterMove []TaskCard
			for _, c := range f.rec.taskCards(round) {
				switch {
				case c.Moved:
					if int64(old) != c.CardID || sawNew {
						t.Errorf("moved update %+v", c)
					}
					sawMoved = true
				case c.From != 0:
					if c.CardID != int64(moved) || c.From != int64(old) || c.Under != a.CardID || c.State != CardRunning {
						t.Errorf("first update of the new card %+v (approval card %d)", c, a.CardID)
					}
					sawNew = true
				case sawMoved:
					afterMove = append(afterMove, c)
				}
			}
			if !sawMoved || !sawNew {
				t.Fatalf("moved %v, new %v", sawMoved, sawNew)
			}
			last := afterMove[len(afterMove)-1]
			if last.State != CardDone || last.CardID != int64(moved) {
				t.Errorf("the end went to card %d (%s), want the new card %d", last.CardID, last.State, moved)
			}
			for _, c := range afterMove {
				if c.CardID == int64(old) {
					t.Errorf("the old card got an update after the move: %+v", c)
				}
			}
		})
	}
}

// A declined action keeps the round on its task card.
func TestDeclinedRoundKeepsItsCard(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.exec[task.Kiro].then(ask(askInstall))
	f.send(f.text(chatA, "加个依赖"))
	f.started(task.Kiro)
	round := f.lastRound(chatA)
	a := f.pendingApproval(f.taskOf(round).ID)
	old := f.count(`SELECT card_id FROM round WHERE id=?`, round)
	f.approve(chatA, a, false)
	f.started(task.Kiro)
	f.waitRound(round, task.RoundDone)
	if n := f.count(`SELECT card_id FROM round WHERE id=?`, round); n != old {
		t.Fatalf("round card %d after a decline, want %d", n, old)
	}
	for _, c := range f.rec.taskCards(round) {
		if c.Moved || c.From != 0 {
			t.Fatalf("decline moved the card: %+v", c)
		}
	}
}
