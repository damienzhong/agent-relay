package setup

import (
	"context"
	"sync"
	"time"
)

// clock is a settable time source for the service and the task store.
type clock struct {
	mu sync.Mutex
	t  time.Time
}

func newClock() *clock { return &clock{t: time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)} }

func (c *clock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.t
}

func (c *clock) Advance(d time.Duration) {
	c.mu.Lock()
	c.t = c.t.Add(d)
	c.mu.Unlock()
}

// fakeGUI stands in for the app's GUI process (task 14).
type fakeGUI struct {
	mu        sync.Mutex
	app       AppStatus
	move      MoveResult
	loginItem LoginItemState
	folder    string
	exe       string
	grant     bool
	asked     int
	notes     []Notification
	panes     []SettingsPane
}

func (g *fakeGUI) AppStatus(context.Context) (AppStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.app, nil
}

func (g *fakeGUI) MoveApp(context.Context) (MoveResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.move.Moved {
		g.app.InApplications = true
	}
	return g.move, nil
}

func (g *fakeGUI) LoginItem(context.Context) (LoginItemState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.loginItem, nil
}

func (g *fakeGUI) OpenSettings(_ context.Context, p SettingsPane) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.panes = append(g.panes, p)
	return nil
}

func (g *fakeGUI) PickFolder(context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.folder == "" {
		return "", ErrCancelled
	}
	return g.folder, nil
}

func (g *fakeGUI) PickExecutable(context.Context) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.exe == "" {
		return "", ErrCancelled
	}
	return g.exe, nil
}

func (g *fakeGUI) RequestNotifications(context.Context) (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.asked++
	return g.grant, nil
}

func (g *fakeGUI) Notify(_ context.Context, n Notification) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.notes = append(g.notes, n)
	return nil
}

func (g *fakeGUI) notifications() []Notification {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]Notification(nil), g.notes...)
}

func (g *fakeGUI) set(fn func(g *fakeGUI)) {
	g.mu.Lock()
	defer g.mu.Unlock()
	fn(g)
}

// fakeSecrets is the keychain.
type fakeSecrets struct {
	mu sync.Mutex
	m  map[string]string
}

func (f *fakeSecrets) Set(service, account, value string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.m == nil {
		f.m = map[string]string{}
	}
	f.m[service+"/"+account] = value
	return nil
}

func (f *fakeSecrets) get(service, account string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.m[service+"/"+account]
}

// fakeVerifier is the real-run fixture: every check passes unless fail
// names a code; hold blocks until released.
type fakeVerifier struct {
	mu     sync.Mutex
	reqs   []VerifyRequest
	fail   string // item ID to fail with code "sandbox_inactive"
	offers []string
	hold   chan struct{}
}

func (f *fakeVerifier) Verify(ctx context.Context, req VerifyRequest) (VerifyResult, error) {
	f.mu.Lock()
	f.reqs = append(f.reqs, req)
	hold, fail, offers := f.hold, f.fail, f.offers
	f.mu.Unlock()
	if hold != nil {
		select {
		case <-hold:
		case <-ctx.Done():
			return VerifyResult{}, ctx.Err()
		}
	}
	labels := VerifyLabels(req.Executor)
	var items []Item
	failed := false
	for _, l := range labels {
		it := Item{ID: l[0], Label: l[1], Status: Pass}
		switch {
		case failed:
			it.Status = Todo
		case l[0] == fail:
			it.Status, it.Code, failed = Fail, "sandbox_inactive", true
		}
		items = append(items, it)
	}
	return VerifyResult{Items: items, EffortOffers: offers}, nil
}

func (f *fakeVerifier) requests() []VerifyRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]VerifyRequest(nil), f.reqs...)
}
