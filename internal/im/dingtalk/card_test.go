package dingtalk

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// notifier runs the real card renderer on the fixture's channel.
func (f *fixture) notifier() *card.Notifier {
	f.t.Helper()
	n, err := card.New(card.Config{DB: f.db, Store: task.New(f.db, time.Now), Location: time.UTC,
		Outbound: func(id im.ID) im.Outbound {
			if id == ID {
				return f.ch
			}
			return nil
		}})
	if err != nil {
		f.t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- n.Run(ctx) }()
	f.t.Cleanup(func() {
		cancel()
		<-done
	})
	return n
}

var ownerChat = scheduler.Chat{BindingID: 7, Channel: ID, ChatID: convA}

// cardRequests are the card send and update requests whose body names
// bizID, as "POST" and "PUT".
func (f *fixture) cardRequests(bizID string) []string {
	var out []string
	for _, r := range f.srv.Requests() {
		if (r.Path == pathCardSend || r.Path == pathCardUpdate) && bytes.Contains(r.Body, []byte(`"cardBizId":"`+bizID+`"`)) {
			out = append(out, r.Method)
		}
	}
	return out
}

// TestCardBizIDKeptOnRetry (R7.3): the card renderer writes the cardBizId
// before the first send; when that send's outcome is unsure it first
// updates by the same cardBizId (the card was made: done, no second card),
// and when the update says there is no such card it sends again with the
// same cardBizId.
func TestCardBizIDKeptOnRetry(t *testing.T) {
	f := newFixture(t)
	f.held()
	n := f.notifier()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	// The platform made the card, the answer was lost.
	f.srv.Fail(pathCardSend, dingtalktest.Failure{Hang: true})
	d, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-1", State: card.VerifyReceived, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	var platformID string
	if err := f.db.QueryRow(`SELECT platform_id FROM card WHERE id = ?`, d.CardID).Scan(&platformID); err != nil {
		t.Fatal(err)
	}
	if d.PlatformID != platformID || len(platformID) != 36 {
		t.Fatalf("delivery %+v, card row %q", d, platformID)
	}
	if got := strings.Join(f.cardRequests(platformID), ","); got != "POST,PUT" {
		t.Fatalf("requests for the card: %s, want the send and the reconciling update", got)
	}
	if len(f.srv.Cards()) != 1 {
		t.Fatalf("%d cards made", len(f.srv.Cards()))
	}

	// The send failed before the card was made: the update finds nothing,
	// the card goes out again with the same cardBizId.
	f.srv.Fail(pathCardSend, dingtalktest.Failure{Status: 500, Code: "system.error"})
	d2, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-2", State: card.VerifyReceived, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.Join(f.cardRequests(d2.PlatformID), ","); got != "POST,PUT,POST" {
		t.Fatalf("requests for the second card: %s", got)
	}
	cards := f.srv.Cards()
	if len(cards) != 2 || cards[1].BizID != d2.PlatformID || d2.PlatformID == platformID {
		t.Fatalf("cards %+v", cards)
	}
	// The update in place uses the same cardBizId.
	if _, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, CardID: d2.CardID, VerifyID: "v-2", State: card.VerifyUpdated, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	ups := f.srv.Updates()
	if last := ups[len(ups)-1]; last.BizID != d2.PlatformID || !strings.Contains(last.CardData, "卡片能更新") {
		t.Fatalf("update %+v", last)
	}
}

// TestReconnectRetriesTheCardUpdate (R7.4): an update that failed while
// the platform had trouble is tried again as soon as the connection is
// back (Reconnected → Notifier.Retry), not when its backoff ends.
func TestReconnectRetriesTheCardUpdate(t *testing.T) {
	f := newFixture(t) // default timers: the silence watch must not reconnect on its own here
	n := f.notifier()
	f.mu.Lock()
	f.onReconnect = n.Retry
	f.mu.Unlock()
	f.receive()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	d, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-3", State: card.VerifyReceived, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	// Three failures: the renderer's backoff (1, 2, then 4 seconds) puts
	// the next attempt about 4 seconds after the third.
	f.srv.Fail(pathCardUpdate, dingtalktest.Failure{Status: 500, Code: "system.error"}, dingtalktest.Failure{Status: 500, Code: "system.error"},
		dingtalktest.Failure{Status: 500, Code: "system.error"})
	updated := make(chan error, 1)
	go func() {
		_, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, CardID: d.CardID, VerifyID: "v-3", State: card.VerifyUpdated, At: time.Now()})
		updated <- err
	}()
	f.waitFor("three failed updates", func() bool { return len(f.cardRequests(d.PlatformID)) == 1+3 })
	if err := f.srv.Disconnect(clientA); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	select {
	case err := <-updated:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(30 * time.Second):
		t.Fatal("the update was never retried")
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Fatalf("the update was retried %v after the reconnection: it waited for its backoff", took)
	}
	if f.reconnected() != 1 {
		t.Fatalf("reconnected %d", f.reconnected())
	}
	if got := strings.Join(f.cardRequests(d.PlatformID), ","); got != "POST,PUT,PUT,PUT,PUT" {
		t.Fatalf("requests %s", got)
	}
}
