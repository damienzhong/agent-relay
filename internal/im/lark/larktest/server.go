// Package larktest is a fake Lark open platform for tests, on httptest:
// the tenant token, the messages API (send with uuid dedup, reply, patch),
// image and file uploads, message resources, the long connection (the
// endpoint request and a websocket speaking the SDK's frames) and the
// accounts domain's device registration. Everything is synthetic.
package larktest

import (
	"encoding/json"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
)

// Message is a message an app sent (send or reply).
type Message struct {
	ID      string
	AppID   string
	ChatID  string // receive_id of a send; empty for a reply
	ReplyTo string // the message a reply answers
	MsgType string
	Content string // the content string as sent
	UUID    string
	Body    []byte // the request body as sent
}

// Patch is a card update.
type Patch struct {
	ID      string
	AppID   string
	Content string
	Body    []byte
}

// Upload is an uploaded image or file.
type Upload struct {
	Kind     string // image or file
	Key      string // image_key or file_key given back
	Name     string // the part's file name
	FileType string // file_type of a file; image_type of an image
	FileName string // file_name field of a file
	Data     []byte
}

// Resource is what GET .../resources/:file_key answers.
type Resource struct {
	Type string // the type query it expects: image or file
	Data []byte
	// Code, when not 0, is answered as an error (Status, default 400).
	Code   int
	Status int
}

// Request is an API request the server got.
type Request struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Size   int
}

// Failure is an error answer.
type Failure struct {
	Status int
	Code   int
	Msg    string
	Header map[string]string
}

// Server is the fake platform. Its fields are guarded by Lock and Unlock
// (the With helper).
type Server struct {
	URL string
	t   testing.TB
	srv *httptest.Server

	mu sync.Mutex
	// Apps are the App IDs and secrets the server accepts.
	Apps      map[string]string
	Tenants   map[string]string // App ID → tenant_key, for events built with Event helpers
	tokens    map[string]string // token → App ID
	seq       int
	uuids     map[string]string // App ID + uuid → message ID
	Messages  []Message
	Patches   []Patch
	Uploads   []Upload
	Resources map[string]Resource // message ID + "/" + file key
	Requests  []Request
	// Fail, when set, may answer an API request (not the token or the
	// long connection) with an error instead.
	Fail func(r *http.Request, body []byte) *Failure
	// EndpointCode, when not 0, answers the long connection's endpoint
	// request with this code.
	EndpointCode int

	// Bots and Scopes are the app checks (bot/v3/info, application/v6/
	// scopes): an app missing from Bots has a bot named after it; NoBot
	// apps answer without one. An app missing from Scopes has the three
	// AgentRelay needs.
	Bots   map[string]string          // App ID → bot name
	NoBot  map[string]bool            // App ID → no bot ability
	Scopes map[string]map[string]bool // App ID → scope → granted
	// Groups are the group chats each app's bot is in (im/v1/chats); an
	// app missing from it lacks the scope to list them.
	Groups map[string][]map[string]string
	reg    wsReg
	ws     map[string]*wsConn // App ID → connected client
	up     *sync.Cond
	acc    accounts
}

// New starts a fake platform that accepts app with secret.
func New(t testing.TB, app, secret string) *Server {
	s := &Server{t: t, Apps: map[string]string{app: secret}, Tenants: map[string]string{}, tokens: map[string]string{},
		uuids: map[string]string{}, Resources: map[string]Resource{}, ws: map[string]*wsConn{}}
	s.up = sync.NewCond(&s.mu)
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	s.URL = s.srv.URL
	t.Cleanup(s.Close)
	return s
}

// Close ends the server and its connections.
func (s *Server) Close() {
	s.mu.Lock()
	for _, c := range s.ws {
		c.close()
	}
	s.mu.Unlock()
	s.srv.CloseClientConnections()
	s.srv.Close()
}

// With runs f with the server's state locked.
func (s *Server) With(f func(s *Server)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	f(s)
}

func (s *Server) next(prefix string) string {
	s.seq++
	return prefix + strconv.Itoa(s.seq)
}

func (s *Server) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/open-apis/auth/v3/tenant_access_token/internal":
		s.token(w, r)
	case r.URL.Path == "/callback/ws/endpoint":
		s.endpoint(w, r)
	case r.URL.Path == "/ws":
		s.accept(w, r)
	case r.URL.Path == "/oauth/v1/app/registration":
		s.registration(w, r)
	case strings.HasPrefix(r.URL.Path, "/open-apis/"):
		s.api(w, r)
	default:
		http.NotFound(w, r)
	}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppID     string `json:"app_id"`
		AppSecret string `json:"app_secret"`
	}
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	defer s.mu.Unlock()
	if sec, ok := s.Apps[in.AppID]; !ok || sec != in.AppSecret || sec == "" {
		writeJSON(w, http.StatusOK, map[string]any{"code": 10014, "msg": "app secret invalid"})
		return
	}
	tok := s.next("t-synthetic-")
	s.tokens[tok] = in.AppID
	writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "tenant_access_token": tok, "expire": 7200})
}

// DropTokens makes every token issued so far invalid (the next request
// gets 99991663).
func (s *Server) DropTokens() {
	s.mu.Lock()
	s.tokens = map[string]string{}
	s.mu.Unlock()
}

func (s *Server) api(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	s.mu.Lock()
	s.Requests = append(s.Requests, Request{Method: r.Method, Path: r.URL.Path, Query: r.URL.RawQuery, Auth: r.Header.Get("Authorization"), Size: len(body)})
	app, ok := s.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	fail := s.Fail
	s.mu.Unlock()
	if !ok {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 99991663, "msg": "Invalid access token for authorization"})
		return
	}
	if fail != nil {
		if f := fail(r, body); f != nil {
			for k, v := range f.Header {
				w.Header().Set(k, v)
			}
			st := f.Status
			if st == 0 {
				st = http.StatusBadRequest
			}
			writeJSON(w, st, map[string]any{"code": f.Code, "msg": f.Msg})
			return
		}
	}
	p := r.URL.Path
	switch {
	case r.Method == http.MethodPost && p == "/open-apis/im/v1/messages":
		s.message(w, app, "", body)
	case r.Method == http.MethodPost && strings.HasPrefix(p, "/open-apis/im/v1/messages/") && strings.HasSuffix(p, "/reply"):
		s.message(w, app, strings.TrimSuffix(strings.TrimPrefix(p, "/open-apis/im/v1/messages/"), "/reply"), body)
	case r.Method == http.MethodPatch && strings.HasPrefix(p, "/open-apis/im/v1/messages/"):
		var in struct {
			Content string `json:"content"`
		}
		_ = json.Unmarshal(body, &in)
		s.mu.Lock()
		s.Patches = append(s.Patches, Patch{ID: strings.TrimPrefix(p, "/open-apis/im/v1/messages/"), AppID: app, Content: in.Content, Body: body})
		s.mu.Unlock()
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{}})
	case r.Method == http.MethodGet && p == "/open-apis/bot/v3/info":
		s.mu.Lock()
		name, ok := s.Bots[app]
		nobot := s.NoBot[app]
		s.mu.Unlock()
		if !ok {
			name = "bot " + app
		}
		if nobot {
			writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok"})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "bot": map[string]any{"activate_status": 2, "app_name": name, "open_id": "ou_bot_" + app}})
	case r.Method == http.MethodGet && p == "/open-apis/application/v6/scopes":
		s.mu.Lock()
		sc, ok := s.Scopes[app]
		s.mu.Unlock()
		if !ok {
			sc = map[string]bool{"im:message.p2p_msg:readonly": true, "im:message:send_as_bot": true, "im:resource": true}
		}
		var list []map[string]any
		for name, granted := range sc {
			g := 0
			if granted {
				g = 1
			}
			list = append(list, map[string]any{"scope_name": name, "grant_status": g, "scope_type": "tenant"})
		}
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "", "data": map[string]any{"scopes": list}})
	case r.Method == http.MethodGet && p == "/open-apis/im/v1/chats":
		s.mu.Lock()
		gs, ok := s.Groups[app]
		s.mu.Unlock()
		if !ok {
			writeJSON(w, http.StatusBadRequest, map[string]any{"code": 99991672, "msg": "Access denied. One of the following scopes is required: [im:chat:readonly]"})
			return
		}
		items := []map[string]string{}
		items = append(items, gs...)
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"items": items, "has_more": false}})
	case r.Method == http.MethodGet && strings.Contains(p, "/resources/"):
		s.resource(w, r)
	case r.Method == http.MethodPost && (p == "/open-apis/im/v1/images" || p == "/open-apis/im/v1/files"):
		s.upload(w, r, body)
	default:
		writeJSON(w, http.StatusNotFound, map[string]any{"code": 99991201, "msg": "resource not find"})
	}
}

func (s *Server) message(w http.ResponseWriter, app, replyTo string, body []byte) {
	var in struct {
		ReceiveID string `json:"receive_id"`
		MsgType   string `json:"msg_type"`
		Content   string `json:"content"`
		UUID      string `json:"uuid"`
	}
	if err := json.Unmarshal(body, &in); err != nil || in.MsgType == "" || in.Content == "" || (replyTo == "" && in.ReceiveID == "") {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 230001, "msg": "invalid request parameter"})
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if in.UUID != "" {
		if id, ok := s.uuids[app+"/"+in.UUID]; ok {
			writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"message_id": id}})
			return
		}
	}
	id := s.next("om_synthetic_")
	if in.UUID != "" {
		s.uuids[app+"/"+in.UUID] = id
	}
	s.Messages = append(s.Messages, Message{ID: id, AppID: app, ChatID: in.ReceiveID, ReplyTo: replyTo, MsgType: in.MsgType,
		Content: in.Content, UUID: in.UUID, Body: body})
	writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{"message_id": id, "msg_type": in.MsgType}})
}

func (s *Server) resource(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/open-apis/im/v1/messages/")
	msg, key, _ := strings.Cut(rest, "/resources/")
	s.mu.Lock()
	res, ok := s.Resources[msg+"/"+key]
	s.mu.Unlock()
	switch {
	case !ok:
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 234003, "msg": "File not in message."})
	case res.Code != 0:
		st := res.Status
		if st == 0 {
			st = http.StatusBadRequest
		}
		writeJSON(w, st, map[string]any{"code": res.Code, "msg": "synthetic refusal"})
	case res.Type != "" && r.URL.Query().Get("type") != res.Type:
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 234001, "msg": "Invalid request param."})
	default:
		w.Header().Set("Content-Type", "application/octet-stream")
		_, _ = w.Write(res.Data)
	}
}

func (s *Server) upload(w http.ResponseWriter, r *http.Request, body []byte) {
	_, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 234001, "msg": "Invalid request param."})
		return
	}
	mr := multipart.NewReader(strings.NewReader(string(body)), params["boundary"])
	up := Upload{Kind: "file"}
	if strings.HasSuffix(r.URL.Path, "/images") {
		up.Kind = "image"
	}
	for {
		part, err := mr.NextPart()
		if err != nil {
			break
		}
		data, _ := io.ReadAll(part)
		switch part.FormName() {
		case "image_type", "file_type":
			up.FileType = string(data)
		case "file_name":
			up.FileName = string(data)
		case "image", "file":
			up.Name, up.Data = part.FileName(), data
		}
	}
	if len(up.Data) == 0 || up.FileType == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"code": 234001, "msg": "Invalid request param."})
		return
	}
	s.mu.Lock()
	field := "file_key"
	if up.Kind == "image" {
		up.Key, field = s.next("img_synthetic_"), "image_key"
	} else {
		up.Key = s.next("file_synthetic_")
	}
	s.Uploads = append(s.Uploads, up)
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "success", "data": map[string]any{field: up.Key}})
}

// Snapshot returns copies of what was sent.
func (s *Server) Snapshot() (msgs []Message, patches []Patch, uploads []Upload, reqs []Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Message(nil), s.Messages...), append([]Patch(nil), s.Patches...), append([]Upload(nil), s.Uploads...),
		append([]Request(nil), s.Requests...)
}

// upgrader accepts the SDK's websocket.
var upgrader = websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}

// deadline for waits in tests.
const wait = 20 * time.Second
