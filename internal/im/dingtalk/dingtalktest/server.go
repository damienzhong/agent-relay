package dingtalktest

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/gorilla/websocket"
)

// Server is the fake platform. Use the accessor methods; they lock.
type Server struct {
	URL string // the new API, the gateway and the old API all answer here

	t   testing.TB
	srv *httptest.Server
	up  websocket.Upgrader

	mu           sync.Mutex
	apps         map[string]string // Client ID → Client Secret
	expireIn     int64
	seq          int
	tokens       map[string]string // valid access token → Client ID
	tokenReqs    int
	requests     []Request
	opens        map[string]int
	subs         map[string][]Subscription
	tickets      map[string]string // unused ticket → Client ID
	conns        map[string][]*Conn
	cards        []Card
	updates      []Card
	messages     []OTO
	uploads      []Upload
	downloads    []DownloadRequest
	fetches      []Fetch
	files        map[string]File
	known        map[string]bool // cardBizIds of cards that exist
	knownInst    map[string]bool // outTrackIds of advanced cards that exist
	delivers     []Instance
	instUpdates  []Instance
	badTemplates map[string]bool
	fail         map[string][]Failure
	noDLPerm     bool
	otoResult    func(OTO) map[string][]string
}

// New starts a fake platform knowing the apps given as Client ID, Client
// Secret pairs.
func New(t testing.TB, idsAndSecrets ...string) *Server {
	t.Helper()
	s := &Server{t: t, apps: map[string]string{}, expireIn: 7200, tokens: map[string]string{}, opens: map[string]int{},
		subs: map[string][]Subscription{}, tickets: map[string]string{}, conns: map[string][]*Conn{}, files: map[string]File{},
		known: map[string]bool{}, knownInst: map[string]bool{}, fail: map[string][]Failure{}}
	for i := 0; i+1 < len(idsAndSecrets); i += 2 {
		s.apps[idsAndSecrets[i]] = idsAndSecrets[i+1]
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/v1.0/oauth2/accessToken", s.token)
	mux.HandleFunc("/v1.0/gateway/connections/open", s.open)
	mux.HandleFunc("/connect", s.connect)
	mux.HandleFunc("/v1.0/im/v1.0/robot/interactiveCards/send", s.api(s.cardSend))
	mux.HandleFunc("/v1.0/im/robots/interactiveCards", s.api(s.cardUpdate))
	mux.HandleFunc("/v1.0/robot/oToMessages/batchSend", s.api(s.batchSend))
	mux.HandleFunc("/v1.0/card/instances/createAndDeliver", s.api(s.deliver))
	mux.HandleFunc("/v1.0/card/instances", s.api(s.instanceUpdate))
	mux.HandleFunc("/v1.0/robot/messageFiles/download", s.api(s.download))
	mux.HandleFunc("/media/upload", s.mediaUpload)
	mux.HandleFunc("/files/", s.fetch)
	s.srv = httptest.NewServer(mux)
	s.URL = s.srv.URL
	t.Cleanup(s.Close)
	return s
}

// Close closes the connections and the server.
func (s *Server) Close() {
	s.mu.Lock()
	var all []*Conn
	for _, cs := range s.conns {
		all = append(all, cs...)
	}
	s.mu.Unlock()
	for _, c := range all {
		c.close()
	}
	s.srv.Close()
}

func (s *Server) next() int {
	s.seq++
	return s.seq
}

// SetExpireIn sets the expireIn of the next access tokens, in seconds.
func (s *Server) SetExpireIn(sec int64) {
	s.mu.Lock()
	s.expireIn = sec
	s.mu.Unlock()
}

// InvalidateTokens makes every access token given so far invalid.
func (s *Server) InvalidateTokens() {
	s.mu.Lock()
	s.tokens = map[string]string{}
	s.mu.Unlock()
}

// Fail queues failures for the next requests to path.
func (s *Server) Fail(path string, fs ...Failure) {
	s.mu.Lock()
	s.fail[path] = append(s.fail[path], fs...)
	s.mu.Unlock()
}

// AddFile makes download code code give f.
func (s *Server) AddFile(code string, f File) {
	s.mu.Lock()
	s.files[code] = f
	s.mu.Unlock()
}

// DenyDownloads makes messageFiles/download answer that the app lacks the
// permission.
func (s *Server) DenyDownloads() {
	s.mu.Lock()
	s.noDLPerm = true
	s.mu.Unlock()
}

// OTOResult sets what batchSend lists as not sent (invalidStaffIdList,
// flowControlledStaffIdList, filteredStaffIdList) for a message.
func (s *Server) OTOResult(f func(OTO) map[string][]string) {
	s.mu.Lock()
	s.otoResult = f
	s.mu.Unlock()
}

// TokenRequests is how many access tokens were asked for.
func (s *Server) TokenRequests() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tokenReqs
}

// Requests returns the API requests so far (not the token, gateway or
// link requests).
func (s *Server) Requests() []Request {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Request(nil), s.requests...)
}

// Cards returns the card sends; Updates the card updates.
func (s *Server) Cards() []Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Card(nil), s.cards...)
}

func (s *Server) Updates() []Card {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Card(nil), s.updates...)
}

// Messages returns the batchSend messages.
func (s *Server) Messages() []OTO {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]OTO(nil), s.messages...)
}

// Uploads returns the media uploads.
func (s *Server) Uploads() []Upload {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Upload(nil), s.uploads...)
}

// Downloads returns the messageFiles/download requests; Fetches the link
// requests.
func (s *Server) Downloads() []DownloadRequest {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]DownloadRequest(nil), s.downloads...)
}

func (s *Server) Fetches() []Fetch {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Fetch(nil), s.fetches...)
}

// Opens is how many endpoint requests of app were accepted.
func (s *Server) Opens(app string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.opens[app]
}

// Subscriptions are the subscriptions of app's last endpoint request.
func (s *Server) Subscriptions(app string) []Subscription {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]Subscription(nil), s.subs[app]...)
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

func apiErr(w http.ResponseWriter, status int, code, msg string) {
	if status == 0 {
		status = http.StatusBadRequest
	}
	writeJSON(w, status, map[string]string{"code": code, "message": msg, "requestid": "synthetic"})
}

// token is POST /v1.0/oauth2/accessToken.
func (s *Server) token(w http.ResponseWriter, r *http.Request) {
	var in struct {
		AppKey    string `json:"appKey"`
		AppSecret string `json:"appSecret"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	s.mu.Lock()
	s.tokenReqs++
	sec, ok := s.apps[in.AppKey]
	if r.Method != http.MethodPost || !ok || sec != in.AppSecret || in.AppSecret == "" {
		s.mu.Unlock()
		apiErr(w, http.StatusBadRequest, "invalidClientIdOrSecret", "无效的clientId或者clientSecret")
		return
	}
	tok := "synthetic-token-" + in.AppKey + "-" + strconv.Itoa(s.next())
	s.tokens[tok] = in.AppKey
	exp := s.expireIn
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]any{"accessToken": tok, "expireIn": exp})
}

// open is POST /v1.0/gateway/connections/open.
func (s *Server) open(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID      string         `json:"clientId"`
		ClientSecret  string         `json:"clientSecret"`
		Subscriptions []Subscription `json:"subscriptions"`
	}
	body, _ := io.ReadAll(r.Body)
	_ = json.Unmarshal(body, &in)
	s.mu.Lock()
	sec, ok := s.apps[in.ClientID]
	if !ok || sec != in.ClientSecret {
		s.mu.Unlock()
		// The gateway's answer to wrong credentials (probe-dingtalk-codex.md).
		apiErr(w, http.StatusUnauthorized, "authFailed", "鉴权失败")
		return
	}
	s.opens[in.ClientID]++
	s.subs[in.ClientID] = in.Subscriptions
	ticket := "synthetic-ticket-" + strconv.Itoa(s.next())
	s.tickets[ticket] = in.ClientID
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]string{"endpoint": "ws" + strings.TrimPrefix(s.URL, "http") + "/connect", "ticket": ticket})
}

// api checks the access token, records the request, answers a queued
// failure, and otherwise runs h, which returns the answer. A Hang failure
// runs h and then drops the connection.
func (s *Server) api(h func(app string, body []byte) (int, any)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		tok := r.Header.Get("x-acs-dingtalk-access-token")
		s.mu.Lock()
		s.requests = append(s.requests, Request{Method: r.Method, Path: r.URL.Path, Token: tok, Body: body})
		app, ok := s.tokens[tok]
		var f *Failure
		if q := s.fail[r.URL.Path]; ok && len(q) > 0 {
			f, s.fail[r.URL.Path] = &q[0], q[1:]
		}
		s.mu.Unlock()
		switch {
		case !ok:
			apiErr(w, http.StatusBadRequest, "InvalidAuthentication", "不合法的access_token")
			return
		case f != nil && !f.Hang:
			apiErr(w, f.Status, f.Code, f.Message)
			return
		}
		status, out := h(app, body)
		if f != nil && f.Hang {
			hang(w)
			return
		}
		writeJSON(w, status, out)
	}
}

// hang drops the connection without an answer.
func hang(w http.ResponseWriter) {
	if hj, ok := w.(http.Hijacker); ok {
		if c, _, err := hj.Hijack(); err == nil {
			c.Close()
		}
	}
}
