package devchat

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"

	"agentrelay/internal/setup"
)

// GUI answers the setup page's GUI requests in --dev (setup.GUI): the
// folder and executable panels wait for an answer through the API (POST
// /api/gui, or an answer given before the panel opened), notifications and
// the other requests only go to the log. The simulated app sits in
// /Applications with its login item enabled unless the API says otherwise.
type GUI struct {
	s *Server

	mu      sync.Mutex
	app     setup.AppStatus
	login   setup.LoginItemState
	answers map[string][]guiAnswer // given before the request, by kind
	pending map[string]chan guiAnswer
	seq     int
	waiting []guiRequest
	log     []string
}

// GUI request kinds the API answers.
const (
	GUIPickFolder     = "pick_folder"
	GUIPickExecutable = "pick_executable"
)

type guiAnswer struct {
	Path   string
	Cancel bool
}

type guiRequest struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
}

func newGUI(s *Server) *GUI {
	return &GUI{s: s, app: setup.AppStatus{Path: "/Applications/AgentRelay.app", InApplications: true, Admin: true},
		login: setup.LoginItemEnabled, answers: map[string][]guiAnswer{}, pending: map[string]chan guiAnswer{}}
}

func (g *GUI) note(format string, args ...any) {
	line := fmt.Sprintf(format, args...)
	g.mu.Lock()
	g.log = append(g.log, line)
	if len(g.log) > 200 {
		g.log = g.log[len(g.log)-200:]
	}
	g.mu.Unlock()
	g.s.logf("devchat gui: %s", line)
}

// AppStatus implements setup.GUI.
func (g *GUI) AppStatus(context.Context) (setup.AppStatus, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.app, nil
}

// MoveApp implements setup.GUI: the simulated app is not moved.
func (g *GUI) MoveApp(context.Context) (setup.MoveResult, error) {
	g.note("move_app: not done in --dev")
	return setup.MoveResult{}, errors.New("模拟渠道下不移动应用")
}

// LoginItem implements setup.GUI.
func (g *GUI) LoginItem(context.Context) (setup.LoginItemState, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.login, nil
}

// OpenSettings implements setup.GUI: only logged.
func (g *GUI) OpenSettings(_ context.Context, pane setup.SettingsPane) error {
	g.note("open_settings %s (not opened in --dev)", pane)
	return nil
}

// PickFolder implements setup.GUI.
func (g *GUI) PickFolder(ctx context.Context) (string, error) { return g.pick(ctx, GUIPickFolder) }

// PickExecutable implements setup.GUI.
func (g *GUI) PickExecutable(ctx context.Context) (string, error) {
	return g.pick(ctx, GUIPickExecutable)
}

// RequestNotifications implements setup.GUI: granted, logged.
func (g *GUI) RequestNotifications(context.Context) (bool, error) {
	g.note("notification_permission: granted (simulated)")
	return true, nil
}

// Notify implements setup.GUI: the notification goes to the log.
func (g *GUI) Notify(_ context.Context, n setup.Notification) error {
	g.note("notify: %s｜%s（%s）", n.Title, n.Body, n.Step)
	return nil
}

// pick waits for the panel's answer: one given in advance, or one posted
// while it waits, until ctx ends.
func (g *GUI) pick(ctx context.Context, kind string) (string, error) {
	g.mu.Lock()
	if q := g.answers[kind]; len(q) > 0 {
		a := q[0]
		g.answers[kind] = q[1:]
		g.mu.Unlock()
		return g.answered(kind, a)
	}
	g.seq++
	id := fmt.Sprintf("gui-%d", g.seq)
	ch := make(chan guiAnswer, 1)
	g.pending[id] = ch
	g.waiting = append(g.waiting, guiRequest{ID: id, Kind: kind})
	g.mu.Unlock()
	g.note("%s %s: waiting for POST /api/gui", kind, id)
	defer g.drop(id)
	select {
	case a := <-ch:
		return g.answered(kind, a)
	case <-ctx.Done():
		return "", ctx.Err()
	case <-g.s.done:
		return "", errors.New("devchat: closed")
	}
}

func (g *GUI) answered(kind string, a guiAnswer) (string, error) {
	if a.Cancel {
		g.note("%s: cancelled", kind)
		return "", setup.ErrCancelled
	}
	real, err := filepath.EvalSymlinks(a.Path)
	if err != nil {
		g.note("%s: %v", kind, err)
		return "", err
	}
	if _, err := os.Stat(real); err != nil {
		return "", err
	}
	g.note("%s: answered", kind)
	return real, nil
}

func (g *GUI) drop(id string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.pending, id)
	for i, r := range g.waiting {
		if r.ID == id {
			g.waiting = append(g.waiting[:i], g.waiting[i+1:]...)
			break
		}
	}
}

// answer gives a panel its answer: the oldest waiting request of kind, or
// the next one to come. It reports whether a waiting request got it.
func (g *GUI) answer(kind string, a guiAnswer) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	for _, r := range g.waiting {
		if r.Kind == kind {
			if ch := g.pending[r.ID]; ch != nil {
				ch <- a
				delete(g.pending, r.ID)
				return true
			}
		}
	}
	g.answers[kind] = append(g.answers[kind], a)
	return false
}

// guiState is what GET /api/gui shows.
type guiState struct {
	Waiting   []guiRequest         `json:"waiting"`
	App       setup.AppStatus      `json:"app"`
	LoginItem setup.LoginItemState `json:"login_item"`
	Log       []string             `json:"log"`
}

func (g *GUI) snapshot() guiState {
	g.mu.Lock()
	defer g.mu.Unlock()
	return guiState{Waiting: append([]guiRequest{}, g.waiting...), App: g.app, LoginItem: g.login, Log: append([]string{}, g.log...)}
}
