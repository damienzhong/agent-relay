package larktest

import (
	"encoding/json"
	"net/http"
	"strconv"
	"sync"
)

// Msg is a synthetic im.message.receive_v1.
type Msg struct {
	EventID      string
	AppID        string
	Tenant       string // header tenant_key (the app's tenant)
	SenderTenant string // sender.tenant_key; empty: the app's tenant
	OpenID       string
	SenderType   string // empty: user
	ChatID       string
	ChatType     string // empty: p2p
	MessageID    string
	ParentID     string
	MsgType      string // empty: text
	Content      string // the content JSON; empty with Text set: a text content
	Text         string
	CreateTime   int64 // ms
}

var eventSeq struct {
	sync.Mutex
	n int
}

func nextID(prefix string) string {
	eventSeq.Lock()
	defer eventSeq.Unlock()
	eventSeq.n++
	return prefix + strconv.Itoa(eventSeq.n)
}

func ms(n int64) string {
	if n == 0 {
		n = 1767225600000
	}
	return strconv.FormatInt(n, 10)
}

func or(s, def string) string {
	if s == "" {
		return def
	}
	return s
}

func mustJSON(v any) []byte {
	b, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return b
}

// TextContent is the content of a text message.
func TextContent(text string) string { return string(mustJSON(map[string]string{"text": text})) }

// MessageEvent is the event JSON of m, in the documented v2 shape.
func MessageEvent(m Msg) []byte {
	content := m.Content
	if content == "" {
		content = TextContent(m.Text)
	}
	return mustJSON(map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": or(m.EventID, nextID("ev-")), "event_type": "im.message.receive_v1",
			"create_time": ms(m.CreateTime), "token": "", "app_id": m.AppID, "tenant_key": m.Tenant},
		"event": map[string]any{
			"sender": map[string]any{
				"sender_id":   map[string]any{"union_id": "on_synthetic", "user_id": "", "open_id": m.OpenID},
				"sender_type": or(m.SenderType, "user"),
				"tenant_key":  or(m.SenderTenant, m.Tenant),
			},
			"message": map[string]any{
				"message_id": or(m.MessageID, nextID("om_in_")), "root_id": m.ParentID, "parent_id": m.ParentID,
				"create_time": ms(m.CreateTime), "update_time": ms(m.CreateTime), "chat_id": m.ChatID,
				"chat_type": or(m.ChatType, "p2p"), "message_type": or(m.MsgType, "text"), "content": content,
				"mentions": []any{}, "user_agent": "synthetic",
			},
		},
	})
}

// Click is a synthetic card.action.trigger.
type Click struct {
	EventID        string
	AppID          string
	Tenant         string
	OperatorTenant string // empty: the app's tenant
	OpenID         string
	ChatID         string // open_chat_id
	MessageID      string // open_message_id
	Value          map[string]any
	CreateTime     int64
}

// CallbackEvent is the callback JSON of c, in the documented 2.0 shape.
func CallbackEvent(c Click) []byte {
	return mustJSON(map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": or(c.EventID, nextID("cb-")), "token": "", "create_time": ms(c.CreateTime),
			"event_type": "card.action.trigger", "tenant_key": c.Tenant, "app_id": c.AppID},
		"event": map[string]any{
			"operator": map[string]any{"tenant_key": or(c.OperatorTenant, c.Tenant), "user_id": "", "open_id": c.OpenID},
			"token":    "c-synthetic",
			"action":   map[string]any{"value": c.Value, "tag": "button"},
			"host":     "im_message",
			"context":  map[string]any{"open_message_id": c.MessageID, "open_chat_id": c.ChatID},
		},
	})
}

// Menu is a synthetic application.bot.menu_v6.
type Menu struct {
	EventID string
	AppID   string
	Tenant  string
	OpenID  string
	Key     string
}

// MenuEvent is the event JSON of m.
func MenuEvent(m Menu) []byte {
	return mustJSON(map[string]any{
		"schema": "2.0",
		"header": map[string]any{"event_id": or(m.EventID, nextID("menu-")), "event_type": "application.bot.menu_v6",
			"create_time": ms(0), "token": "", "app_id": m.AppID, "tenant_key": m.Tenant},
		"event": map[string]any{
			"operator":  map[string]any{"operator_name": "synthetic", "operator_id": map[string]any{"union_id": "on_synthetic", "user_id": "", "open_id": m.OpenID}},
			"event_key": m.Key,
			"timestamp": 1767225600,
		},
	})
}

// accounts is the accounts domain's device registration: begin gives a
// device code and the verification URL, polls answer from Polls in order
// (the last one repeats).
type accounts struct {
	Polls    []map[string]any
	Begins   int
	PollN    int
	ExpireIn int
	Interval int
	Fail     bool // begin answers a server error
}

// Registration programs the device registration: polls are the poll
// answers in order (the last repeats), expireIn the link's life in seconds
// (0: 600).
func (s *Server) Registration(expireIn int, polls ...map[string]any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.acc = accounts{Polls: polls, ExpireIn: expireIn, Interval: 1}
}

// RegistrationCounts are the begin and poll requests so far.
func (s *Server) RegistrationCounts() (begins, polls int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.acc.Begins, s.acc.PollN
}

// Pending, Denied, Expired and Created are poll answers.
func Pending() map[string]any { return map[string]any{"error": "authorization_pending"} }
func Denied() map[string]any {
	return map[string]any{"error": "access_denied", "error_description": "the user denied"}
}
func Expired() map[string]any {
	return map[string]any{"error": "expired_token", "error_description": "expired"}
}

// Created is a successful poll: the new app's credentials and the user's
// open_id and tenant brand (empty: no user_info).
func Created(app, secret, openID, brand string) map[string]any {
	out := map[string]any{"client_id": app, "client_secret": secret}
	if openID != "" || brand != "" {
		out["user_info"] = map[string]any{"open_id": openID, "tenant_brand": brand}
	}
	return out
}

func (s *Server) registration(w http.ResponseWriter, r *http.Request) {
	_ = r.ParseForm()
	s.mu.Lock()
	defer s.mu.Unlock()
	switch r.PostForm.Get("action") {
	case "begin":
		s.acc.Begins++
		if s.acc.Fail {
			// The domain does not answer: the connection just closes.
			if hj, ok := w.(http.Hijacker); ok {
				if conn, _, err := hj.Hijack(); err == nil {
					conn.Close()
					return
				}
			}
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "server_error"})
			return
		}
		code := s.next("dc-")
		writeJSON(w, http.StatusOK, map[string]any{"device_code": code, "user_code": "SYNTH",
			"verification_uri": s.URL + "/verify", "verification_uri_complete": s.URL + "/verify?code=" + code,
			"interval": s.acc.Interval, "expire_in": s.acc.ExpireIn})
	case "poll":
		s.acc.PollN++
		if len(s.acc.Polls) == 0 {
			writeJSON(w, http.StatusOK, Pending())
			return
		}
		a := s.acc.Polls[0]
		if len(s.acc.Polls) > 1 {
			s.acc.Polls = s.acc.Polls[1:]
		}
		writeJSON(w, http.StatusOK, a)
	default:
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": "invalid_request"})
	}
}

// RegistrationFails makes begin answer a server error (true) or work again.
func (s *Server) RegistrationFails(fail bool) {
	s.mu.Lock()
	s.acc.Fail = fail
	s.mu.Unlock()
}
