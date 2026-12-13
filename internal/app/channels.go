package app

import (
	"context"
	"database/sql"
	"path/filepath"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/im/devchat"
	"agentrelay/internal/im/lark"
	"agentrelay/internal/im/lark/larksetup"
	"agentrelay/internal/setup"
)

// ChannelFactory builds one chat channel: its adapter (im.Adapter, and
// im.Files when it can carry files) and its part of the setup page.
type ChannelFactory interface {
	// ID is the channel: binding.channel, "lark" or "dingtalk".
	ID() im.ID
	New(env ChannelEnv) (*Channel, error)
}

// ChannelEnv is what a channel gets from the assembly.
type ChannelEnv struct {
	DB      *sql.DB
	DataDir string // the real path of the application data directory
	Home    string // the owner's home folder (the earlier Lark bridge's configuration)
	Secrets SecretStore
	// Cards is the card renderer: verification cards, the welcome text,
	// the card a button callback is answered with, retries after a
	// reconnection.
	Cards *card.Notifier
	// Settings are the setup page's settings (for example the Lark menu
	// option); zero until the setup service is built.
	Settings func() setup.Settings
	Logf     func(format string, args ...any)
}

// Channel is a built channel.
type Channel struct {
	Adapter im.Adapter
	// Setup is the channel's steps on the setup page; nil has none.
	Setup setup.ChannelProvider
	// Secrets are the raw app secrets the channel holds, hidden in
	// everything sent; nil holds none.
	Secrets func() []string
	// Connection reports an app's connection for status and doctor:
	// online, connecting or offline, with a reason code. Nil is unknown.
	Connection func(appID string) (state, code string)
	// Dropped counts the events the owner gate dropped, by reason.
	Dropped func() map[string]int
	// Close releases the channel after its Receive returned.
	Close func()
}

// channelList is the explicit list of channels, in the order the setup
// page offers them. With --dev the simulated channel takes the place of
// the real ones in both styles (the data model only knows "lark" and
// "dingtalk", and one ID has one adapter).

func channelList(dev *devchat.Server) []ChannelFactory {
	if dev != nil {
		return []ChannelFactory{devFactory{dev, devchat.Lark}, devFactory{dev, devchat.DingTalk}}
	}
	return []ChannelFactory{
		larkFactory{},
		dingtalkFactory{},
	}
}

// larkFactory is the Lark (international) channel, task 17.
type larkFactory struct{}

func (larkFactory) ID() im.ID { return lark.ID }

func (larkFactory) New(env ChannelEnv) (*Channel, error) {
	ch, err := lark.New(lark.Config{DB: env.DB, Secrets: env.Secrets,
		Latest:      func(ctx context.Context, id string) (im.Card, error) { return env.Cards.Latest(ctx, id) },
		Reconnected: env.Cards.Retry, Logf: env.Logf})
	if err != nil {
		return nil, err
	}
	// The setup page's default is the QR code; with the earlier bridge's
	// configuration on this Mac, 「用我已经有的 Lark 应用」 with its App ID.
	mode, bridge := larksetup.ModeScan, ""
	if env.Home != "" {
		if bridge = setup.OldBridgeApp(env.Home); bridge != "" {
			mode = larksetup.ModeOwn
		}
	}
	prov, err := larksetup.New(larksetup.Config{Channel: ch, DB: env.DB, Secrets: env.Secrets, Cards: env.Cards,
		StateFile:   filepath.Join(env.DataDir, "lark-setup.json"),
		DefaultMode: mode, OldBridgeApp: bridge,
		OldBridgeRunning: func(ctx context.Context) (setup.OldBridgeProc, error) {
			return setup.OldBridgeRunning(ctx, env.Home)
		},
		StopOldBridge: func(ctx context.Context) error { return setup.StopOldBridge(ctx, env.Home) },
		MenuEnabled:   func() bool { return env.Settings().LarkMenu }, Logf: env.Logf})
	if err != nil {
		ch.Close()
		return nil, err
	}
	return &Channel{Adapter: ch, Setup: prov, Secrets: ch.Secrets, Dropped: ch.Dropped,
		Connection: func(app string) (string, string) {
			st := ch.Status(app)
			switch st.State {
			case lark.StateOnline:
				return "online", ""
			case lark.StateConnecting:
				return "connecting", st.Code
			}
			return "offline", st.Code
		},
		Close: func() {
			prov.Close()
			ch.Close()
			lark.FlushStdout()
		}}, nil
}

// devFactory is one style of the local simulated channel (--dev).
type devFactory struct {
	srv *devchat.Server
	id  im.ID
}

func (f devFactory) ID() im.ID { return f.id }

func (f devFactory) New(ChannelEnv) (*Channel, error) {
	a := f.srv.Adapter(f.id)
	return &Channel{Adapter: a, Setup: f.srv.Provider(f.id), Dropped: a.Dropped,
		Connection: func(string) (string, string) {
			if a.Online() {
				return "online", "devchat"
			}
			return "offline", "devchat"
		}}, nil
}
