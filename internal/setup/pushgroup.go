package setup

import (
	"context"
	"errors"
	"time"
)

// Where IDE pushes go (Settings.IDEPushTo; kiro-bridge's
// lark-notify.target): the notification chat, a Lark group its bot is in,
// or both. "" is the private chat.
const (
	PushDM    = "dm"
	PushGroup = "group"
	PushBoth  = "both"
)

// PushGroupChat is a group chat the notification chat's bot is in.
type PushGroupChat struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// ErrGroupScope: the app may not list the groups its bot is in.
var ErrGroupScope = errors.New("setup: the app may not list its groups")

// GroupLister is a channel provider whose bot can be in groups (Lark).
type GroupLister interface {
	// Groups lists the group chats app's bot is in; ErrGroupScope when
	// the app lacks the scope (GroupScope says which).
	Groups(ctx context.Context, app string) ([]PushGroupChat, error)
	GroupScope() string
	// AssociateGroup makes messages into chatID go out as app.
	AssociateGroup(chatID, app string)
}

// PushTargetView is 「推到哪里」 of the IDE push on the console's 通知.
type PushTargetView struct {
	To        string          `json:"to"` // dm, group or both
	Group     string          `json:"group,omitempty"`
	GroupName string          `json:"group_name,omitempty"`
	Groups    []PushGroupChat `json:"groups,omitempty"`
	// Problem says why groups are not offered: not_lark (the
	// notification chat is not Lark), no_scope (Scope is missing), failed.
	Problem string `json:"problem,omitempty"`
	Scope   string `json:"scope,omitempty"`
}

// groupsTTL is how long a group list is reused.
const groupsTTL = time.Minute

type groupCache struct {
	app    string
	at     time.Time
	groups []PushGroupChat
	err    error
}

// notifyApp is the notification chat's Lark app and its provider; "" when
// the chat is not Lark.
func (s *Service) notifyApp(ctx context.Context) (string, GroupLister) {
	st := s.Settings()
	var channel, app string
	if err := s.db.QueryRowContext(ctx, `SELECT channel, app_id FROM binding WHERE id=?`, st.NotifyBinding).Scan(&channel, &app); err != nil {
		return "", nil
	}
	gl, ok := s.chans[channel].(GroupLister)
	if !ok || app == "" {
		return "", nil
	}
	return app, gl
}

// pushTarget is the console's 「推到哪里」: the setting and the groups the
// bot is in (cached for groupsTTL).
func (s *Service) pushTarget(ctx context.Context) *PushTargetView {
	st := s.Settings()
	v := &PushTargetView{To: st.IDEPushTo, Group: st.IDEPushGroup, GroupName: st.IDEPushGroupName}
	if v.To == "" {
		v.To = PushDM
	}
	app, gl := s.notifyApp(ctx)
	if gl == nil {
		v.Problem = "not_lark"
		return v
	}
	groups, err := s.groups(ctx, app, gl)
	switch {
	case errors.Is(err, ErrGroupScope):
		v.Problem, v.Scope = "no_scope", gl.GroupScope()
	case err != nil:
		v.Problem = "failed"
	}
	v.Groups = groups
	return v
}

func (s *Service) groups(ctx context.Context, app string, gl GroupLister) ([]PushGroupChat, error) {
	s.mu.Lock()
	c := s.groupList
	s.mu.Unlock()
	if c != nil && c.app == app && time.Since(c.at) < groupsTTL {
		return c.groups, c.err
	}
	groups, err := gl.Groups(ctx, app)
	if err != nil && !errors.Is(err, ErrGroupScope) {
		s.logf("push groups: %v", err)
	}
	s.mu.Lock()
	s.groupList = &groupCache{app: app, at: time.Now(), groups: groups, err: err}
	s.mu.Unlock()
	return groups, err
}

// setPushGroup is the console's group for IDE pushes: one of the groups
// the bot is in now; "" clears it.
func (s *Service) setPushGroup(ctx context.Context, chatID string) (string, error) {
	if chatID == "" {
		return "", s.state.update(func(p *persisted) { p.Settings.IDEPushGroup, p.Settings.IDEPushGroupName = "", "" })
	}
	app, gl := s.notifyApp(ctx)
	if gl == nil {
		return "", ErrWorkspace{"通知私聊不是 Lark，推不了群"}
	}
	s.mu.Lock()
	s.groupList = nil // the list as it is now
	s.mu.Unlock()
	groups, err := s.groups(ctx, app, gl)
	if err != nil {
		return "", ErrWorkspace{"读不到机器人所在的群"}
	}
	for _, g := range groups {
		if g.ChatID == chatID {
			gl.AssociateGroup(chatID, app)
			return g.Name, s.state.update(func(p *persisted) { p.Settings.IDEPushGroup, p.Settings.IDEPushGroupName = chatID, g.Name })
		}
	}
	return "", ErrWorkspace{"机器人不在这个群里了"}
}

// associatePushGroup makes the saved group's messages go out as the
// notification chat's app (the channel only knows the apps of private
// chats); the app calls it at start through ApplyConsoleSettings.
func (s *Service) associatePushGroup(ctx context.Context) {
	st := s.Settings()
	if st.IDEPushGroup == "" {
		return
	}
	if app, gl := s.notifyApp(ctx); gl != nil {
		gl.AssociateGroup(st.IDEPushGroup, app)
	}
}
