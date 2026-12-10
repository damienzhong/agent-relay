package card

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/im"
	"agentrelay/internal/policy"
	"agentrelay/internal/scheduler"
)

// Guard test: card updates that fail are retried, only the cards: the
// task runs once, the approval is asked once and its card sent once, also
// when the Notifier restarts between the retries. This runs the real
// scheduler (internal/scheduler) on a plain workspace with a fake Codex.
func TestCardRetryDoesNotRerunOrReask(t *testing.T) {
	f := newFixture(t)
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(root, "notes")
	for _, d := range []string{ws, filepath.Join(root, "app"), filepath.Join(root, "home"), filepath.Join(root, "tmp")} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ws, "周报.md"), []byte("第一版\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	f.exec(`UPDATE workspace_root SET real_path=? WHERE workspace_id=1`, ws)
	f.exec(`UPDATE workspace SET executor='codex' WHERE id=1`)
	f.exec(`INSERT INTO executor_profile (id, executor, cli_path, cli_version, home_dir, login_state, git_run_check, plain_run_check, updated_at)
		VALUES (1, 'codex', '/synthetic/codex', 'v', '/synthetic/codex-home', 'passed', 'passed', 'passed', 0)`)
	f.exec(`INSERT INTO setup_profile (id, binding_id, executor_profile_id, effective, verify_state, line_state, updated_at)
		VALUES (1, 1, 1, 1, 'verified', 'active', 0)`)
	// Every card update fails four times before it goes through.
	f.outs[Lark].fail = func(c call, attempt int) error {
		if c.op == "update_card" && attempt%5 != 0 {
			return errSynthetic("synthetic: 502")
		}
		return nil
	}
	ex := executortest.New("codex")
	ex.Plan = executortest.Plan{Steps: []string{"读了周报"},
		Actions: []executor.ActionRequest{{Action: policy.Action{Kind: policy.KindCommand, Command: "npm install left-pad"}}},
		Result:  executor.Result{Reply: "周报改好了。"}}
	reg := executor.NewRegistry()
	if err := reg.Register(ex); err != nil {
		t.Fatal(err)
	}
	sw := &swap{n: f.n}
	s, err := scheduler.New(scheduler.Config{Store: f.store, Executors: reg, Notifier: sw, AppData: filepath.Join(root, "app"),
		Home: filepath.Join(root, "home"), User: "tester", TmpDir: filepath.Join(root, "tmp"), Now: time.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	ctx := context.Background()
	if _, err := s.Recover(ctx); err != nil {
		t.Fatal(err)
	}
	ev := im.Event{Kind: im.EventMessage, Channel: Lark, AppID: "app-a", SenderID: "owner-a", ChatID: "chat-a", ChatType: im.ChatDirect,
		MessageID: "om_owner", Text: "把周报改一下", DedupKey: im.DedupKey(Lark, "app-a", "m1"), BindingID: 1}
	if err := s.Handle(ctx, ev); err != nil {
		t.Fatal(err)
	}
	approval := waitFor(t, func() int64 {
		var id int64
		f.db.QueryRow(`SELECT COALESCE(MAX(id), 0) FROM approval`).Scan(&id)
		return id
	})
	f.settle()
	f.advance(3*time.Second, 500*time.Millisecond)
	f.restart() // a restart of the Notifier between retries
	sw.set(f.n)
	tap := im.Event{Kind: im.EventCallback, Channel: Lark, AppID: "app-a", SenderID: "owner-a", ChatID: "chat-a",
		Callback: &im.Callback{Object: im.CallbackApproval, ID: itoa(approval), Option: im.OptionApprove},
		DedupKey: im.DedupKey(Lark, "app-a", "cb1"), BindingID: 1}
	if err := s.Handle(ctx, tap); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() int64 {
		return int64(f.count(`SELECT COUNT(*) FROM round WHERE state='done'`))
	})
	for i := 0; i < 200 && f.count(`SELECT COUNT(*) FROM card WHERE sent_rev < desired_rev`) > 0; i++ {
		f.advance(time.Minute, 10*time.Second)
	}
	if n := f.count(`SELECT COUNT(*) FROM card WHERE sent_rev < desired_rev`); n != 0 {
		t.Fatalf("%d cards not delivered", n)
	}
	if n := len(ex.Requests()); n != 1 {
		t.Fatalf("the executor ran %d times", n)
	}
	for q, want := range map[string]int{`SELECT COUNT(*) FROM approval`: 1, `SELECT COUNT(*) FROM run`: 1, `SELECT COUNT(*) FROM round`: 1,
		`SELECT COUNT(*) FROM task`: 1} {
		if n := f.count(q); n != want {
			t.Fatalf("%s = %d, want %d", q, n, want)
		}
	}
	sent, failedUpdates, approvalCards := f.outs[Lark].snapshot(), 0, 0
	for _, c := range sent {
		if c.op == "update_card" && c.err != nil {
			failedUpdates++
		}
		if c.op == "send_card" && strings.HasPrefix(c.card.Title, "等你确认") {
			approvalCards++
		}
	}
	t.Logf("%d requests, %d failed updates, %d approval cards; cards: %v", len(sent), failedUpdates, approvalCards, ops(sent))
	if failedUpdates == 0 || approvalCards != 1 {
		t.Fatalf("%d failed updates, %d approval cards sent", failedUpdates, approvalCards)
	}
	// After the approval the round went on in a new task card (R1.4): the
	// first one points down to it, the new one to the result message.
	var current string
	if err := f.db.QueryRow(`SELECT platform_id FROM card WHERE id=(SELECT card_id FROM round)`).Scan(&current); err != nil || current == "om_1" {
		t.Fatalf("the round's card is %q (%v), want a new card", current, err)
	}
	lastOf := func(id string) call {
		var last call
		for _, c := range sent {
			// the card's latest content: an update, or its first send when
			// the round had ended before it went out
			if c.err == nil && (c.op == "update_card" || c.op == "send_card") && c.ref.ID == id {
				last = c
			}
		}
		return last
	}
	if first := lastOf("om_1"); !strings.HasPrefix(first.card.Title, "等你确认｜") || !strings.Contains(first.card.Body, "进度在下面的卡片里") {
		t.Fatalf("the first task card ends as %q:\n%s", first.card.Title, first.card.Body)
	}
	if last := lastOf(current); !isResultTitle(last.card.Title) || last.card.Body != "结果在下面一条消息。" {
		t.Fatalf("the task card ends as %q:\n%s", last.card.Title, last.card.Body)
	}
	results := 0
	for _, c := range sent {
		if c.err == nil && c.op == "send_card" && isResultTitle(c.card.Title) && strings.Contains(c.card.Body, "周报改好了。") {
			results++
		}
	}
	if results != 1 {
		t.Fatalf("%d result messages with the reply", results)
	}
	if got := f.count(`SELECT COUNT(*) FROM card WHERE kind='approval' AND delivery_state='sent'`); got != 1 {
		t.Fatalf("approval card not delivered: %d", got)
	}
}

// swap hands the scheduler's intents to the fixture's current Notifier.
type swap struct {
	mu sync.Mutex
	n  *Notifier
}

func (s *swap) set(n *Notifier) {
	s.mu.Lock()
	s.n = n
	s.mu.Unlock()
}

func (s *swap) Notify(ctx context.Context, in scheduler.Intent) {
	s.mu.Lock()
	n := s.n
	s.mu.Unlock()
	n.Notify(ctx, in)
}

// waitFor polls fn (real time) until it returns a non-zero value.
func waitFor(t *testing.T, fn func() int64) int64 {
	t.Helper()
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if v := fn(); v != 0 {
			return v
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("timed out")
	return 0
}
