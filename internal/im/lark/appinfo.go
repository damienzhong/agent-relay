package lark

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
)

// Open platform paths of the app checks (verification/probes.md P47): the
// bot (机器人能力) and the granted scopes; the app's version, publishing and
// availability need scopes an ordinary bot does not have.
const (
	pathBotInfo = "/open-apis/bot/v3/info"
	pathScopes  = "/open-apis/application/v6/scopes"
)

// BotInfo is the app's bot as the platform reports it.
type BotInfo struct {
	Name   string // app_name
	OpenID string // the bot's open_id
	// Active: activate_status 2, the bot ability is on.
	Active bool
}

// ErrNoBot: the app has no bot ability.
var ErrNoBot = errors.New("lark: the app has no bot")

// AppBot asks the platform for appID's bot with secret.
func (c *Channel) AppBot(ctx context.Context, appID, secret string) (BotInfo, error) {
	cl := &client{base: c.base, appID: appID, secret: secret, hc: c.hc, now: c.now}
	resp, _, err := cl.request(ctx, "bot", http.MethodGet, pathBotInfo, nil, "", nil)
	if err != nil {
		return BotInfo{}, err
	}
	defer resp.Body.Close()
	var a struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
		Bot  *struct {
			Status int    `json:"activate_status"`
			Name   string `json:"app_name"`
			OpenID string `json:"open_id"`
		} `json:"bot"`
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, maxAnswer))
	if err != nil {
		return BotInfo{}, &Error{Op: "bot", Status: resp.StatusCode, Err: transport(err)}
	}
	if err := json.Unmarshal(b, &a); err != nil {
		return BotInfo{}, &Error{Op: "bot", Status: resp.StatusCode, Err: errors.New("unreadable answer")}
	}
	if a.Code != 0 {
		return BotInfo{}, &Error{Op: "bot", Status: resp.StatusCode, Code: a.Code, Msg: a.Msg}
	}
	if a.Bot == nil {
		return BotInfo{}, ErrNoBot
	}
	return BotInfo{Name: a.Bot.Name, OpenID: a.Bot.OpenID, Active: a.Bot.Status == 2}, nil
}

// AppScopes returns the app's tenant scopes and whether each is granted
// (grant_status 1).
func (c *Channel) AppScopes(ctx context.Context, appID, secret string) (map[string]bool, error) {
	cl := &client{base: c.base, appID: appID, secret: secret, hc: c.hc, now: c.now}
	var out struct {
		Scopes []struct {
			Name   string `json:"scope_name"`
			Grant  int    `json:"grant_status"`
			Target string `json:"scope_type"`
		} `json:"scopes"`
	}
	if err := cl.call(ctx, "scopes", http.MethodGet, pathScopes, nil, "", nil, &out); err != nil {
		return nil, err
	}
	m := map[string]bool{}
	for _, s := range out.Scopes {
		if s.Target != "" && s.Target != "tenant" {
			continue
		}
		m[s.Name] = m[s.Name] || s.Grant == 1
	}
	return m, nil
}
