package app

import (
	"context"
	"path/filepath"

	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/im/dingtalk/dingtalksetup"
)

// dingtalkFactory is the DingTalk enterprise app robot channel, task 16.
type dingtalkFactory struct{}

func (dingtalkFactory) ID() im.ID { return dingtalk.ID }

func (dingtalkFactory) New(env ChannelEnv) (*Channel, error) {
	ch, err := dingtalk.New(dingtalk.Config{DB: env.DB, Secrets: env.Secrets,
		Latest:      func(ctx context.Context, id string) (im.Card, error) { return env.Cards.Latest(ctx, id) },
		Reconnected: env.Cards.Retry, Logf: env.Logf})
	if err != nil {
		return nil, err
	}
	prov, err := dingtalksetup.New(dingtalksetup.Config{Channel: ch, DB: env.DB, Secrets: env.Secrets, Cards: env.Cards,
		StateFile: filepath.Join(env.DataDir, "dingtalk-setup.json"), RevealAssets: revealAssets(env.Home), Logf: env.Logf})
	if err != nil {
		ch.Close()
		return nil, err
	}
	return &Channel{Adapter: ch, Setup: prov, Secrets: ch.Secrets, Dropped: ch.Dropped,
		Connection: dingtalkConnection(ch),
		Close: func() {
			prov.Close()
			ch.Close()
		}}, nil
}

// connStatuses are what dingtalkConnection reads: a channel's connection by
// Client ID.
type connStatuses interface {
	Status(clientID string) dingtalk.ConnStatus
}

// dingtalkConnection is Channel.Connection for DingTalk. app is the
// binding's app_id, 「Client ID/企业 ID」, while connections are kept by Client
// ID: looked up with the whole string, an online line read as offline.
func dingtalkConnection(ch connStatuses) func(app string) (string, string) {
	return func(app string) (string, string) {
		st := ch.Status(dingtalk.ClientOf(app))
		switch st.State {
		case dingtalk.StateOnline:
			return "online", ""
		case dingtalk.StateConnecting:
			return "connecting", st.Code
		}
		return "offline", st.Code
	}
}
