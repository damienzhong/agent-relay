package lark

import (
	"context"
	"errors"
	"time"
)

// errSecret is a secret this channel could not read.
type errSecret struct{ code string }

func (e errSecret) Error() string { return "lark: app secret: " + e.code }

func secretCode(err error) string {
	var es errSecret
	if errors.As(err, &es) {
		return es.code
	}
	return "error"
}

// secretOf returns app's secret: the one Hold gave or read before, else
// the secret file's entry at ref.
func (c *Channel) secretOf(app, ref string) (string, error) {
	c.mu.Lock()
	sec, ok := c.secrets[app]
	c.mu.Unlock()
	if ok {
		return sec, nil
	}
	service, account, ok := ParseSecretRef(ref)
	if !ok || c.cfg.Secrets == nil {
		return "", errSecret{ConnNoSecret}
	}
	sec, err := c.cfg.Secrets.Get(service, account)
	if err != nil || sec == "" {
		return "", errSecret{ConnNoSecret}
	}
	c.mu.Lock()
	c.secrets[app] = sec
	c.mu.Unlock()
	return sec, nil
}

// clientFor returns the API client of app.
func (c *Channel) clientFor(app string) (*client, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl := c.clients[app]; cl != nil {
		return cl, nil
	}
	sec, ok := c.secrets[app]
	if !ok {
		return nil, errSecret{ConnNoSecret}
	}
	cl := &client{base: c.base, appID: app, secret: sec, hc: c.hc, now: c.now}
	c.clients[app] = cl
	return cl, nil
}

// appForChat finds the app whose bot talks in chatID: the latest binding
// with that private chat, or the only app this channel knows.
func (c *Channel) appForChat(ctx context.Context, chatID string) (string, error) {
	app, ref, err := chatApp(ctx, c.cfg.DB, chatID)
	switch {
	case err == nil:
		if _, err := c.secretOf(app, ref); err != nil {
			return "", err
		}
		return app, nil
	case !errors.Is(err, errNoApp):
		return "", err
	}
	c.mu.Lock()
	app, ok := c.pending[chatID]
	c.mu.Unlock()
	if ok {
		if _, err := c.secretOf(app, SecretRef(app)); err != nil {
			return "", err
		}
		return app, nil
	}
	return c.onlyApp()
}

// Associate records that chatID is a private chat of app's bot before any
// binding has it, so replies into it (the setup page's first card) go out
// as that app.
func (c *Channel) Associate(chatID, app string) {
	if chatID == "" || app == "" {
		return
	}
	c.mu.Lock()
	c.pending[chatID] = app
	c.mu.Unlock()
}

// appForMessage finds the app that sent msgID: remembered from the send,
// or the chat of its card row, or the only app this channel knows.
func (c *Channel) appForMessage(ctx context.Context, msgID string) (string, error) {
	c.mu.Lock()
	s, ok := c.sent[msgID]
	c.mu.Unlock()
	if ok {
		return s.app, nil
	}
	chat, err := cardChat(ctx, c.cfg.DB, msgID)
	switch {
	case err == nil:
		return c.appForChat(ctx, chat)
	case !errors.Is(err, errNoApp):
		return "", err
	}
	return c.onlyApp()
}

func (c *Channel) onlyApp() (string, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.secrets) != 1 {
		return "", errNoApp
	}
	for app := range c.secrets {
		return app, nil
	}
	return "", errNoApp
}

// clientForChat is appForChat and clientFor.
func (c *Channel) clientForChat(ctx context.Context, chatID string) (*client, string, error) {
	app, err := c.appForChat(ctx, chatID)
	if err != nil {
		return nil, "", err
	}
	cl, err := c.clientFor(app)
	return cl, app, err
}

// created remembers that this channel created msgID now, for the 14 days
// and for finding its app.
func (c *Channel) created(msgID, app string) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sent) >= 4096 {
		for id, s := range c.sent {
			if now.Sub(s.at) >= updateWindow {
				delete(c.sent, id)
			}
		}
	}
	c.sent[msgID] = sentMsg{app: app, at: now}
}

// tooOld reports whether this channel created msgID 14 days ago or more.
// A message created before the restart is checked by the platform
// (230031).
func (c *Channel) tooOld(msgID string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	s, ok := c.sent[msgID]
	return ok && c.now().Sub(s.at) >= updateWindow
}

// updateSlot takes one of msgID's 5 updates a second; it returns how long
// to wait when none is left.
func (c *Channel) updateSlot(msgID string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return takeSlot(c.updates, msgID, c.now(), updatesPerSecond, time.Second)
}

// chatSlot takes one of chatID's 5 sends a second.
func (c *Channel) chatSlot(chatID string) time.Duration {
	c.mu.Lock()
	defer c.mu.Unlock()
	return takeSlot(c.chats, chatID, c.now(), sendsPerSecond, time.Second)
}
