package setup

import (
	"context"
	"sync"
	"testing"
)

// groupChannel is a Lark-like channel whose bot is in groups.
type groupChannel struct {
	*fakeChannel
	mu         sync.Mutex
	groups     []PushGroupChat
	noScope    bool
	associated map[string]string
}

func (g *groupChannel) Groups(context.Context, string) ([]PushGroupChat, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.noScope {
		return nil, ErrGroupScope
	}
	return append([]PushGroupChat(nil), g.groups...), nil
}

func (g *groupChannel) GroupScope() string { return "im:chat:readonly" }

func (g *groupChannel) AssociateGroup(chatID, app string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.associated[chatID] = app
}

// 「推到哪里」 of the IDE push: shown while the push is on; without the
// scope the page names it; a group the bot is in is saved with its name
// and its messages go out as the notification chat's app; one it is not
// in is refused.
func TestPushTarget(t *testing.T) {
	gc := &groupChannel{associated: map[string]string{}, noScope: true}
	f := newFixture(t, func(f *fixture) {
		gc.fakeChannel = f.ch
		f.cfg.Channels = []ChannelProvider{gc}
	})
	p := newPage(t, f)
	p.open()
	f.svc.SetConsole(&fakeConsole{})
	if _, err := f.db.Exec(`INSERT INTO binding (id, channel, platform, app_id, keychain_ref, owner_user_id, owner_chat_id, created_at)
		VALUES (5, 'lark', 'larksuite', 'cli_app', 'kc', 'ou_owner', 'oc_owner', 0)`); err != nil {
		t.Fatal(err)
	}
	if err := f.svc.state.update(func(p *persisted) { p.Settings.NotifyBinding, p.Settings.IDEPush = 5, true }); err != nil {
		t.Fatal(err)
	}
	pt := f.svc.pushTarget(context.Background())
	if pt.To != PushDM || pt.Problem != "no_scope" || pt.Scope != "im:chat:readonly" {
		t.Fatalf("no scope: %+v", pt)
	}
	gc.mu.Lock()
	gc.noScope, gc.groups = false, []PushGroupChat{{ChatID: "oc_group", Name: "研发群"}}
	gc.mu.Unlock()
	for k, v := range map[string]string{"ide_push_to": "both", "ide_push_group": "oc_group"} {
		if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": k, "value": v}}); e != "" {
			t.Fatalf("%s: %s", k, e)
		}
	}
	st := f.svc.Settings()
	if st.IDEPushTo != PushBoth || st.IDEPushGroup != "oc_group" || st.IDEPushGroupName != "研发群" {
		t.Fatalf("saved %+v", st)
	}
	gc.mu.Lock()
	app := gc.associated["oc_group"]
	gc.mu.Unlock()
	if app != "cli_app" {
		t.Fatalf("associated %q", app)
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "ide_push_group", "value": "oc_other"}}); e == "" {
		t.Fatal("a group the bot is not in was accepted")
	}
	if e := p.action(ActionRequest{Action: "console_setting", Args: map[string]string{"key": "ide_push_to", "value": "everywhere"}}); e == "" {
		t.Fatal("an unknown target was accepted")
	}
}
