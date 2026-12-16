package scheduler

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// The offline gap ops kept (the Mac slept) goes on the task card of the
// first message after it, from its first update to its end, and only
// there: the next message's card does not say it again.
func TestOfflineGapOnTheNextTaskCard(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	from := f.clock.Now().Add(-40 * time.Minute)
	to := f.clock.Now().Add(-8 * time.Minute)
	f.sql(`UPDATE ops_state SET offline_from=?, offline_to=? WHERE id=1`, from.UnixMilli(), to.UnixMilli())
	note := fmt.Sprintf("%s%d-%d", NoteOfflinePrefix, from.UnixMilli(), to.UnixMilli())

	f.send(f.text(chatA, "第一件"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	cards := f.rec.taskCards(r1)
	if len(cards) == 0 || !slices.Contains(cards[0].Notes, note) {
		t.Fatalf("first card %+v", cards)
	}
	if end := f.endCard(r1); !slices.Contains(end.Notes, note) {
		t.Errorf("end card notes %v", end.Notes)
	}
	if got := f.str(`SELECT COALESCE(offline_from, '') FROM ops_state`); got != "" {
		t.Errorf("gap still kept: %s", got)
	}

	f.send(f.text(chatA, "/new 第二件"))
	f.started(task.Kiro)
	r2 := f.lastRound(chatA)
	f.waitRound(r2, task.RoundDone)
	for _, c := range f.rec.taskCards(r2) {
		for _, n := range c.Notes {
			if strings.HasPrefix(n, NoteOfflinePrefix) {
				t.Fatalf("second task told the gap again: %v", c.Notes)
			}
		}
	}
}
