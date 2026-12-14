package lark

import (
	"context"
	"errors"
	"net/http"
	"net/url"
)

// pathChats lists the group chats the bot is in (im/v1/chats; any of
// im:chat, im:chat:readonly, im:chat:read, im:chat.group_info:readonly).
const pathChats = "/open-apis/im/v1/chats"

// GroupScope is the scope the setup page asks for to list the groups.
const GroupScope = "im:chat:readonly"

// Group is a group chat the app's bot is in.
type Group struct {
	ChatID string `json:"chat_id"`
	Name   string `json:"name"`
}

// ErrNoGroupScope: the app has none of the scopes that list its groups.
var ErrNoGroupScope = errors.New("lark: the app may not list its groups")

// maxGroupPages bounds the listing (100 groups a page).
const maxGroupPages = 5

// Groups lists the group chats app's bot is in (its secret under ref),
// for pushes to a group (IDE 做完推到群). P2P chats are not listed.
func (c *Channel) Groups(ctx context.Context, app, ref string) ([]Group, error) {
	if _, err := c.secretOf(app, ref); err != nil {
		return nil, err
	}
	cl, err := c.clientFor(app)
	if err != nil {
		return nil, err
	}
	var out []Group
	token := ""
	for page := 0; page < maxGroupPages; page++ {
		q := url.Values{"page_size": {"100"}}
		if token != "" {
			q.Set("page_token", token)
		}
		var data struct {
			Items     []Group `json:"items"`
			PageToken string  `json:"page_token"`
			HasMore   bool    `json:"has_more"`
		}
		if err := cl.call(ctx, "chats", http.MethodGet, pathChats, q, "", nil, &data); err != nil {
			if code := codeOf(err); code == CodeScopeMissing || code == CodeNoPermission {
				return nil, ErrNoGroupScope
			}
			return nil, err
		}
		for _, g := range data.Items {
			if g.ChatID != "" {
				out = append(out, g)
			}
		}
		if !data.HasMore || data.PageToken == "" {
			break
		}
		token = data.PageToken
	}
	return out, nil
}
