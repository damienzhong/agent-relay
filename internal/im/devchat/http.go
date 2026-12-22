package devchat

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/setup"
)

// maxFile bounds a file the owner attaches (above every platform limit).
const maxFile = 64 << 20

// routes is the API. Requests must come to the loopback address itself
// (Host), not from a web page (no Origin), and writes must be JSON, so a
// page in a browser cannot drive the simulated owner.
func (s *Server) routes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/state", s.getState)
	mux.HandleFunc("POST /api/send", s.postSend)
	mux.HandleFunc("POST /api/click", s.postClick)
	mux.HandleFunc("POST /api/fail", s.postFail)
	mux.HandleFunc("GET /api/messages", s.getMessages)
	mux.HandleFunc("GET /api/messages/{id}", s.getMessage)
	mux.HandleFunc("GET /api/files/{id}", s.getFile)
	mux.HandleFunc("GET /api/gui", s.getGUI)
	mux.HandleFunc("POST /api/gui", s.postGUI)
	mux.HandleFunc("POST /api/gui/app", s.postGUIApp)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if r.Host != s.Addr() {
			http.Error(w, "wrong host", http.StatusMisdirectedRequest)
			return
		}
		if r.Header.Get("Origin") != "" {
			http.Error(w, "browser requests are not accepted", http.StatusForbidden)
			return
		}
		if r.Method == http.MethodPost {
			if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
				http.Error(w, "Content-Type must be application/json", http.StatusUnsupportedMediaType)
				return
			}
		}
		mux.ServeHTTP(w, r)
	})
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	enc := json.NewEncoder(w)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(v)
}

func fail(w http.ResponseWriter, code int, format string, args ...any) {
	writeJSON(w, code, map[string]string{"error": fmt.Sprintf(format, args...)})
}

func readJSON(r *http.Request, v any) error {
	dec := json.NewDecoder(io.LimitReader(r.Body, 1<<20))
	dec.DisallowUnknownFields()
	return dec.Decode(v)
}

func (s *Server) adapterFor(w http.ResponseWriter, ch im.ID) *Adapter {
	if ch == "" {
		ch = Lark
	}
	a := s.adapters[ch]
	if a == nil {
		fail(w, http.StatusBadRequest, "unknown channel %q (lark or dingtalk)", ch)
	}
	return a
}

type styleState struct {
	Identity
	Binding int64          `json:"binding"` // the effective binding, 0 when not bound
	Online  bool           `json:"online"`  // the scheduler receives its events
	Dropped map[string]int `json:"dropped"` // events the owner gate dropped, by reason
	Setup   state          `json:"setup"`
}

func (s *Server) getState(w http.ResponseWriter, r *http.Request) {
	out := struct {
		URL    string               `json:"url"`
		Styles map[im.ID]styleState `json:"styles"`
		GUI    guiState             `json:"gui"`
	}{URL: s.URL(), Styles: map[im.ID]styleState{}, GUI: s.gui.snapshot()}
	for _, id := range styles() {
		a := s.adapters[id]
		b, _ := a.binding(r.Context())
		out.Styles[id] = styleState{Identity: a.id, Binding: b.ID, Online: a.Online(), Dropped: a.Dropped(), Setup: a.prov.state()}
	}
	writeJSON(w, http.StatusOK, out)
}

// sendRequest is a private-chat message, by default from the owner.
type sendRequest struct {
	Channel im.ID    `json:"channel"`
	Text    string   `json:"text"`
	Files   []string `json:"files"` // absolute paths of files to attach
	Quote   string   `json:"quote"` // the message replied to (long press)
	Sender  string   `json:"sender"`
	Chat    string   `json:"chat"`
	Group   bool     `json:"group"`
	// Again delivers an earlier inbound message once more, with its ID and
	// dedup key, as a platform redelivery.
	Again string `json:"again"`
}

type sendReply struct {
	MessageID string `json:"message_id"`
	Result    string `json:"result"` // admitted, setup, or why the gate dropped it
}

func (s *Server) postSend(w http.ResponseWriter, r *http.Request) {
	var req sendRequest
	if err := readJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	a := s.adapterFor(w, req.Channel)
	if a == nil {
		return
	}
	var ev im.Event
	var msg *Message
	if req.Again != "" {
		s.mu.Lock()
		old := s.byID[req.Again]
		s.mu.Unlock()
		if old == nil || old.ev == nil {
			fail(w, http.StatusNotFound, "no inbound message %q", req.Again)
			return
		}
		ev, msg = *old.ev, old
	} else {
		var atts []im.Attachment
		var names []string
		for _, p := range req.Files {
			att, err := s.attach(p)
			if err != nil {
				fail(w, http.StatusBadRequest, "file %q: %v", p, err)
				return
			}
			atts = append(atts, att)
			names = append(names, att.Name)
		}
		from := "owner"
		if req.Sender != "" && req.Sender != a.id.OwnerID {
			from = "other"
		}
		s.mu.Lock()
		msg = s.add(&Message{Channel: a.id.Channel, ChatID: firstOf(req.Chat, a.id.ChatID), From: from, Kind: "text",
			Quote: req.Quote, Text: req.Text, Files: names})
		ev = a.event(im.EventMessage, msg.ID, req.Sender, req.Chat, req.Group)
		ev.Text, ev.Attachments, ev.QuotedID = req.Text, atts, req.Quote
		msg.ev = &ev
		s.mu.Unlock()
	}
	res := a.deliver(r.Context(), ev)
	s.mu.Lock()
	msg.Result = res
	s.mu.Unlock()
	s.logf("devchat %s: message %s: %s", a.id.Channel, msg.ID, res)
	writeJSON(w, http.StatusOK, sendReply{MessageID: msg.ID, Result: res})
}

// attach reads a file the owner attaches.
func (s *Server) attach(path string) (im.Attachment, error) {
	if !filepath.IsAbs(path) {
		return im.Attachment{}, errors.New("not an absolute path")
	}
	f, err := os.Open(path)
	if err != nil {
		return im.Attachment{}, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, maxFile+1))
	if err != nil {
		return im.Attachment{}, err
	}
	if len(b) > maxFile {
		return im.Attachment{}, errors.New("larger than 64 MiB")
	}
	kind := im.AttachmentFile
	switch strings.ToLower(filepath.Ext(path)) {
	case ".png", ".jpg", ".jpeg", ".gif", ".webp", ".heic":
		kind = im.AttachmentImage
	}
	s.mu.Lock()
	s.seq++
	key := "res-" + strconv.FormatInt(s.seq, 10)
	s.files[key] = b
	s.mu.Unlock()
	return im.Attachment{Kind: kind, Name: filepath.Base(path), ResourceKey: key, Size: int64(len(b))}, nil
}

func firstOf(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// clickRequest presses a button of a Lark-style card.
type clickRequest struct {
	Channel   im.ID  `json:"channel"`
	MessageID string `json:"message_id"`
	Button    string `json:"button"` // the button's text (the first with it); empty with Index
	Index     *int   `json:"index"`  // the card's buttons, then its rows' buttons
	Sender    string `json:"sender"`
}

type clickReply struct {
	Result string    `json:"result"`
	Card   *CardView `json:"card,omitempty"` // the callback's answer: the card after the click
}

func (s *Server) postClick(w http.ResponseWriter, r *http.Request) {
	var req clickRequest
	if err := readJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	a := s.adapterFor(w, req.Channel)
	if a == nil {
		return
	}
	if !a.id.Buttons {
		fail(w, http.StatusBadRequest, "DingTalk-style cards have no buttons: reply quoting the card, or use #n")
		return
	}
	m, ok := s.Message(req.MessageID)
	if !ok || m.Card == nil {
		fail(w, http.StatusNotFound, "no card %q", req.MessageID)
		return
	}
	// The card's buttons, then the buttons of its rows, in order.
	all := append([]ButtonView(nil), m.Card.Buttons...)
	for _, r := range m.Card.Rows {
		if r.Button != nil {
			all = append(all, *r.Button)
		}
	}
	var btn *ButtonView
	for i, b := range all {
		if (req.Index != nil && *req.Index == i) || (req.Index == nil && b.Text == req.Button) {
			btn = &all[i]
			break
		}
	}
	if btn == nil {
		fail(w, http.StatusNotFound, "the card has no button %q", req.Button)
		return
	}
	s.mu.Lock()
	in := s.add(&Message{Channel: a.id.Channel, ChatID: m.ChatID, From: "owner", Kind: "callback", Quote: m.ID, Text: btn.Text})
	if req.Sender != "" && req.Sender != a.id.OwnerID {
		in.From = "other"
	}
	s.mu.Unlock()
	ev := a.event(im.EventCallback, in.ID, req.Sender, m.ChatID, false)
	ev.MessageID = m.ID // Lark: open_message_id is the card's message
	ev.Callback = &im.Callback{Object: btn.Object, ID: btn.ID, Option: btn.Option}
	res := a.deliver(r.Context(), ev)
	s.mu.Lock()
	in.Result = res
	s.mu.Unlock()
	out := clickReply{Result: res}
	if c := s.cardsOf(); c != nil && res == ResultAdmitted {
		ctx, cancel := context.WithTimeout(r.Context(), 2*time.Second)
		if latest, err := c.Latest(ctx, m.ID); err == nil {
			out.Card = viewOf(latest)
		}
		cancel()
	}
	s.logf("devchat %s: click on %s: %s", a.id.Channel, m.ID, res)
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) getMessages(w http.ResponseWriter, r *http.Request) {
	after, _ := strconv.ParseInt(r.URL.Query().Get("after"), 10, 64)
	writeJSON(w, http.StatusOK, map[string]any{"messages": s.Messages(im.ID(r.URL.Query().Get("channel")), after)})
}

func (s *Server) getMessage(w http.ResponseWriter, r *http.Request) {
	m, ok := s.Message(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, "no message %q", r.PathValue("id"))
		return
	}
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) getFile(w http.ResponseWriter, r *http.Request) {
	b, ok := s.file(r.PathValue("id"))
	if !ok {
		fail(w, http.StatusNotFound, "no file %q", r.PathValue("id"))
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	_, _ = w.Write(b)
}

func (s *Server) getGUI(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, s.gui.snapshot())
}

// guiRequestBody answers a folder or executable panel.
type guiRequestBody struct {
	Kind   string `json:"kind"` // pick_folder (default) or pick_executable
	Path   string `json:"path"`
	Cancel bool   `json:"cancel"`
}

func (s *Server) postGUI(w http.ResponseWriter, r *http.Request) {
	var req guiRequestBody
	if err := readJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	if req.Kind == "" {
		req.Kind = GUIPickFolder
	}
	if req.Kind != GUIPickFolder && req.Kind != GUIPickExecutable {
		fail(w, http.StatusBadRequest, "unknown kind %q", req.Kind)
		return
	}
	if !req.Cancel && !filepath.IsAbs(req.Path) {
		fail(w, http.StatusBadRequest, "path must be absolute")
		return
	}
	waiting := s.gui.answer(req.Kind, guiAnswer{Path: req.Path, Cancel: req.Cancel})
	writeJSON(w, http.StatusOK, map[string]bool{"answered_waiting": waiting})
}

// appRequest sets the simulated app location and login item.
type appRequest struct {
	Path           *string `json:"path"`
	InApplications *bool   `json:"in_applications"`
	Translocated   *bool   `json:"translocated"`
	Admin          *bool   `json:"admin"`
	LoginItem      *string `json:"login_item"`
}

func (s *Server) postGUIApp(w http.ResponseWriter, r *http.Request) {
	var req appRequest
	if err := readJSON(r, &req); err != nil {
		fail(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	g := s.gui
	g.mu.Lock()
	if req.Path != nil {
		g.app.Path = *req.Path
	}
	if req.InApplications != nil {
		g.app.InApplications = *req.InApplications
	}
	if req.Translocated != nil {
		g.app.Translocated = *req.Translocated
	}
	if req.Admin != nil {
		g.app.Admin = *req.Admin
	}
	if req.LoginItem != nil {
		g.login = setup.LoginItemState(*req.LoginItem)
	}
	g.mu.Unlock()
	writeJSON(w, http.StatusOK, g.snapshot())
}

// failRequest makes the next Files file sends of a style fail.
type failRequest struct {
	Channel im.ID `json:"channel"`
	Files   int   `json:"files"`
}

// postFail is POST /api/fail: the next file sends of the style fail, as an
// upload that never arrives.
func (s *Server) postFail(w http.ResponseWriter, r *http.Request) {
	var req failRequest
	if err := readJSON(r, &req); err != nil || req.Files < 0 {
		fail(w, http.StatusBadRequest, "bad request: %v", err)
		return
	}
	if s.adapterFor(w, req.Channel) == nil {
		return
	}
	s.mu.Lock()
	if s.failFiles == nil {
		s.failFiles = map[im.ID]int{}
	}
	s.failFiles[req.Channel] = req.Files
	s.mu.Unlock()
	writeJSON(w, http.StatusOK, map[string]int{"files": req.Files})
}
