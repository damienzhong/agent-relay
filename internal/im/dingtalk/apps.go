package dingtalk

import (
	"context"
	"errors"
	"time"

	"agentrelay/internal/secret"
)

// errSecret is a secret this channel could not read.
type errSecret struct{ code string }

func (e errSecret) Error() string { return "dingtalk: app secret: " + e.code }

func secretCode(err error) string {
	var es errSecret
	if errors.As(err, &es) {
		return es.code
	}
	return "error"
}

// secretOf returns app's secret: the one Hold gave or read before, else
// the keychain item at ref.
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
		if errors.Is(err, secret.ErrAccessDenied) {
			return "", errSecret{ConnSecretLocked}
		}
		return "", errSecret{ConnNoSecret}
	}
	c.mu.Lock()
	c.secrets[app] = sec
	c.mu.Unlock()
	return sec, nil
}

func (c *Channel) newClient(app, secret string) *apiClient {
	return &apiClient{base: c.base, oapi: c.oapi, appKey: app, secret: secret, hc: c.hc, bulk: c.bulk, now: c.now}
}

// clientFor returns the API client of app (one access token per app).
func (c *Channel) clientFor(app string) (*apiClient, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if cl := c.clients[app]; cl != nil {
		return cl, nil
	}
	sec, ok := c.secrets[app]
	if !ok {
		return nil, errSecret{ConnNoSecret}
	}
	cl := c.newClient(app, sec)
	c.clients[app] = cl
	return cl, nil
}

// ownerOf finds the app and owner of chatID: the latest binding with that
// private chat. The owner's staffId receives the sends.
func (c *Channel) ownerOf(ctx context.Context, chatID string) (chatOwner, *apiClient, error) {
	o, err := chatApp(ctx, c.cfg.DB, chatID)
	if err != nil {
		return chatOwner{}, nil, err
	}
	if _, err := c.secretOf(o.client, o.ref); err != nil {
		return chatOwner{}, nil, err
	}
	cl, err := c.clientFor(o.client)
	return o, cl, err
}

// appForCard finds the app that sent card bizID: remembered from the send,
// or the chat of its card row, or the only app this channel knows.
func (c *Channel) appForCard(ctx context.Context, bizID string) (string, error) {
	c.mu.Lock()
	s, ok := c.sent[bizID]
	c.mu.Unlock()
	if ok {
		return s.app, nil
	}
	chat, err := cardChat(ctx, c.cfg.DB, bizID)
	switch {
	case err == nil:
		o, err := chatApp(ctx, c.cfg.DB, chat)
		if err != nil {
			return "", err
		}
		if _, err := c.secretOf(o.client, o.ref); err != nil {
			return "", err
		}
		return o.client, nil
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

// created remembers that this channel sent card bizID now, for finding its
// app at the next update.
func (c *Channel) created(bizID, app string) {
	now := c.now()
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.sent) >= 4096 {
		for id, s := range c.sent {
			if now.Sub(s.at) >= 24*time.Hour {
				delete(c.sent, id)
			}
		}
	}
	c.sent[bizID] = sentCard{app: app, at: now}
}
