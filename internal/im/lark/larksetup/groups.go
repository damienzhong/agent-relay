package larksetup

import (
	"context"
	"errors"

	"agentrelay/internal/im/lark"
	"agentrelay/internal/setup"
)

var _ setup.GroupLister = (*Provider)(nil)

// Groups implements setup.GroupLister: the group chats app's bot is in.
func (p *Provider) Groups(ctx context.Context, app string) ([]setup.PushGroupChat, error) {
	gs, err := p.ch.Groups(ctx, app, lark.SecretRef(app))
	if errors.Is(err, lark.ErrNoGroupScope) {
		return nil, setup.ErrGroupScope
	}
	if err != nil {
		return nil, err
	}
	out := make([]setup.PushGroupChat, 0, len(gs))
	for _, g := range gs {
		out = append(out, setup.PushGroupChat{ChatID: g.ChatID, Name: g.Name})
	}
	return out, nil
}

// GroupScope implements setup.GroupLister.
func (p *Provider) GroupScope() string { return lark.GroupScope }

// AssociateGroup implements setup.GroupLister.
func (p *Provider) AssociateGroup(chatID, app string) { p.ch.Associate(chatID, app) }
