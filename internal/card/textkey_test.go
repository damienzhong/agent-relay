package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// A text reply carries an idempotency key per page (Lark's uuid): a retry
// of a page after an unsure send reuses the page's key, so the platform
// posts it once; different pages have different keys; every key fits
// Lark's 50 characters.
func TestTextPagesKeepTheirKeyAcrossRetries(t *testing.T) {
	f := newFixture(t)
	f.outs[Lark].fail = func(c call, attempt int) error {
		if attempt%2 == 1 {
			return unsureErr{}
		}
		return nil
	}
	f.n.Text(chatFor(1), "", strings.Repeat("恢复在线：中断了 6 分钟，重新入队 1 轮。\n", 400))
	f.settle() // Text returns at once: let Run arm its timer before the clock moves
	f.advance(30*time.Second, 250*time.Millisecond)
	byText := map[string]map[string]bool{}
	pages := 0
	for _, c := range f.outs[Lark].snapshot() {
		if c.op != "send_text" {
			continue
		}
		if c.key == "" || len(c.key) > 50 {
			t.Fatalf("text sent with key %q", c.key)
		}
		if byText[c.text] == nil {
			byText[c.text] = map[string]bool{}
			pages++
		}
		byText[c.text][c.key] = true
	}
	if pages < 2 {
		t.Fatalf("%d pages", pages)
	}
	seen := map[string]bool{}
	for text, ks := range byText {
		if len(ks) != 1 {
			t.Fatalf("one page was sent with %d keys: %.20q", len(ks), text)
		}
		for k := range ks {
			if seen[k] {
				t.Fatal("two pages share a key")
			}
			seen[k] = true
		}
	}
	if n := len(f.outs[Lark].ok()); n != pages {
		t.Fatalf("%d texts delivered, want %d", n, pages)
	}
}

// A completion reminder is a card row sent as text: its key is the card's
// (kept in card.content), so a retry after a restart sends the same key.
func TestReminderTextKeyIsTheCardKey(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 31, 1, "kiro")
	f.notify(running(1, taskID, roundID, cardID, "读了文件"))
	sendTexts := 0
	f.outs[Lark].fail = func(c call, _ int) error {
		if c.op == "send_text" {
			sendTexts++
			if sendTexts == 1 {
				return unsureErr{}
			}
		}
		return nil
	}
	reminder := f.card(1, task.CardReminder, taskID)
	f.notify(scheduler.Reminder{Chat: chatFor(1), CardID: reminder, TaskID: taskID, Number: 31, RoundID: roundID, Done: true,
		Conclusion: "改好了"})
	f.restart()
	f.advance(10*time.Second, 250*time.Millisecond)
	var keys []string
	for _, c := range f.outs[Lark].snapshot() {
		if c.op == "send_text" {
			keys = append(keys, c.key)
		}
	}
	if len(keys) < 2 || keys[0] == "" {
		t.Fatalf("reminder sends with keys %q", keys)
	}
	for _, k := range keys {
		if k != keys[0] {
			t.Fatalf("the reminder's retry after a restart changed its key: %q", keys)
		}
	}
	env := f.row(reminder).content
	if !strings.Contains(env, `"key":"`+keys[0]+`"`) {
		t.Fatalf("the reminder's key %q is not the card's key (content %s)", keys[0], env)
	}
}

// The text a Lark card older than 14 days gets instead of an update has a
// key of its own (the card's key belongs to the card's send), the same on
// a retry of that revision, another one for the next revision.
func TestTooOldFallbackTextKey(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 12, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "做好了。", Files: []scheduler.FileChange{{Path: "a.md", Change: "added"}}, Elapsed: time.Minute})
	cardKey := f.outs[Lark].snapshot()[0].key
	f.clock.Advance(15 * 24 * time.Hour)
	fails := 1
	f.outs[Lark].fail = func(c call, _ int) error {
		if c.op == "send_text" && fails > 0 {
			fails--
			return unsureErr{}
		}
		return nil
	}
	update := func(note string, state scheduler.CardState) {
		f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: state, Reason: task.ReasonCancelled, Kept: true, Reply: "做好了。", Files: []scheduler.FileChange{{Path: "a.md", Change: "added"}},
			Notes: []string{note}, Elapsed: time.Minute})
	}
	update(scheduler.NoteRequeued, scheduler.CardNotDone)
	f.advance(5*time.Second, 250*time.Millisecond)
	update(scheduler.NotePushUnknown, scheduler.CardDone)
	byRevision := map[string][]string{}
	var order []string
	for _, c := range f.outs[Lark].snapshot() {
		if c.op != "send_text" {
			continue
		}
		if c.key == cardKey || c.key == "" || len(c.key) > 50 {
			t.Fatalf("fallback text key %q (card key %q)", c.key, cardKey)
		}
		if byRevision[c.text] == nil {
			order = append(order, c.text)
		}
		byRevision[c.text] = append(byRevision[c.text], c.key)
	}
	if len(order) != 2 {
		t.Fatalf("fallback texts %q", order)
	}
	first, second := byRevision[order[0]], byRevision[order[1]]
	if len(first) != 2 || first[0] != first[1] {
		t.Fatalf("the retried fallback text was sent with keys %q", first)
	}
	if second[0] == first[0] {
		t.Fatal("two revisions' fallback texts share a key")
	}
}
