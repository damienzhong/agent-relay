package control

import (
	"context"
	"encoding/json"
	"sync/atomic"
	"testing"
	"time"
)

func fastQueue(launch func() error) *GUIQueue {
	q := NewGUIQueue(launch)
	q.gap, q.watch = 80*time.Millisecond, 20*time.Millisecond
	return q
}

// A GUI process that is gone (quit, killed) while a request waits is
// replaced: the request is not left waiting for a poller that never comes.
func TestSubmitStartsGUIWhenNobodyPollsForARequest(t *testing.T) {
	var launches atomic.Int32
	q := fastQueue(func() error { launches.Add(1); return nil })
	// A GUI polled a moment ago, so Submit itself does not start one.
	q.mu.Lock()
	q.lastPoll = time.Now()
	q.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := q.Submit(context.Background(), GUIPickFolder, nil)
		done <- err
	}()
	deadline := time.Now().Add(3 * time.Second)
	for launches.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if launches.Load() == 0 {
		t.Fatal("a request nobody polls for never started a GUI process")
	}
	// The new GUI process takes it.
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	r, err := q.Next(ctx)
	if err != nil || r == nil {
		t.Fatalf("Next = %+v, %v", r, err)
	}
	if err := q.Complete(r.ID, json.RawMessage(`{}`), "", ""); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatalf("Submit = %v", err)
	}
	if n := launches.Load(); n != 1 {
		t.Fatalf("launches = %d, want 1 (not one per check)", n)
	}
}

// A GUI process whose file was replaced answers gui_stale. Submit does not
// give that to the caller: it starts a new process and asks again.
func TestSubmitAsksAgainAfterStaleGUI(t *testing.T) {
	var launches atomic.Int32
	q := fastQueue(func() error { launches.Add(1); return nil })
	q.mu.Lock()
	q.lastPoll = time.Now()
	q.mu.Unlock()
	type res struct {
		raw json.RawMessage
		err error
	}
	done := make(chan res, 1)
	go func() {
		raw, err := q.Submit(context.Background(), GUIPickFolder, nil)
		done <- res{raw, err}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	old, err := q.Next(ctx) // the old GUI process takes it ...
	if err != nil || old == nil {
		t.Fatalf("Next = %+v, %v", old, err)
	}
	if err := q.Complete(old.ID, nil, GUIStale, "replaced"); err != nil { // ... and says it is stale
		t.Fatal(err)
	}
	// Nothing is polling now, so a new GUI process is started.
	deadline := time.Now().Add(5 * time.Second)
	for launches.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if launches.Load() == 0 {
		t.Fatal("no new GUI process after gui_stale")
	}
	fresh, err := q.Next(ctx)
	if err != nil || fresh == nil || fresh.Kind != GUIPickFolder {
		t.Fatalf("the new GUI process got %+v, %v", fresh, err)
	}
	if err := q.Complete(fresh.ID, json.RawMessage(`{"path":"/p"}`), "", ""); err != nil {
		t.Fatal(err)
	}
	got := <-done
	if got.err != nil || string(got.raw) != `{"path":"/p"}` {
		t.Fatalf("Submit = %s, %v; want the new process's answer", got.raw, got.err)
	}
}

// A GUI process that is stale again and again does not trap Submit: after
// staleRetries asks the caller gets the error.
func TestSubmitGivesUpOnStaleGUI(t *testing.T) {
	q := fastQueue(func() error { return nil })
	q.mu.Lock()
	q.lastPoll = time.Now()
	q.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := q.Submit(context.Background(), GUIPickFolder, nil)
		done <- err
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	for i := 0; i <= staleRetries; i++ {
		r, err := q.Next(ctx)
		if err != nil || r == nil {
			t.Fatalf("ask %d: Next = %+v, %v", i, r, err)
		}
		_ = q.Complete(r.ID, nil, GUIStale, "")
	}
	select {
	case err := <-done:
		var ge *GUIError
		if !asGUIError(err, &ge) || ge.Code != GUIStale {
			t.Fatalf("Submit = %v, want gui_stale", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Submit kept asking")
	}
}

func asGUIError(err error, target **GUIError) bool {
	ge, ok := err.(*GUIError)
	if ok {
		*target = ge
	}
	return ok
}
