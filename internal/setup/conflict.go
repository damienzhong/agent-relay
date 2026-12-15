package setup

import (
	"context"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/doctor"
)

// One Lark app is one program's (R2.5): Lark gives each event to one of
// the programs connected with the app, so another one takes some of the
// owner's messages and taps and AgentRelay never sees them ("发了消息没
// 反应"). The one AgentRelay can see is the earlier bridge on this Mac
// with the app of a Lark line: the console's health says so with
// 「帮我停掉旧桥接」 for as long as it runs, not only on the setup page.
// Another Mac with the same app cannot be seen from here.

// bridgeEvery bounds how often the processes are listed.
const bridgeEvery = 30 * time.Second

type bridgeCache struct {
	mu   sync.Mutex
	at   time.Time
	find *doctor.Finding
}

// bridgeConflict is the health finding when the earlier bridge runs with
// the app of a Lark line; nil when it does not.
func (s *Service) bridgeConflict(ctx context.Context) *doctor.Finding {
	s.bridge.mu.Lock()
	defer s.bridge.mu.Unlock()
	if !s.bridge.at.IsZero() && s.now().Sub(s.bridge.at) < bridgeEvery {
		return s.bridge.find
	}
	s.bridge.at, s.bridge.find = s.now(), nil
	app := OldBridgeApp(s.cfg.Home)
	if app == "" || !s.larkApp(ctx, app) {
		return nil
	}
	p, err := oldBridgeRunning(ctx, s.cfg.Home)
	if err != nil || !p.Running {
		return nil
	}
	s.bridge.find = &doctor.Finding{Level: "fail", Name: "Lark 应用",
		Text:   "以前的桥接（kiro-bridge）还连着同一个 Lark 应用 " + app,
		Hint:   "Lark 会把一部分消息和按钮交给它，AgentRelay 收不到，表现是发了消息没反应。停掉它，或者给 AgentRelay 单独建一个应用。",
		Action: "stop_bridge"}
	return s.bridge.find
}

// oldBridgeRunning is OldBridgeRunning; a variable for tests.
var oldBridgeRunning = OldBridgeRunning

// larkApp reports whether app is a Lark line's.
func (s *Service) larkApp(ctx context.Context, app string) bool {
	var n int
	err := s.db.QueryRowContext(ctx, `SELECT COUNT(*) FROM binding WHERE channel='lark' AND app_id=?`, strings.TrimSpace(app)).Scan(&n)
	return err == nil && n > 0
}
