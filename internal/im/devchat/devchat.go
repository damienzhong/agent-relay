// Package devchat is the local simulated channel of `agentrelay serve
// --foreground --dev`. A small HTTP API on 127.0.0.1 lets tests and
// walkthrough scripts act as the owner: send private-chat texts (with files),
// reply quoting a card, click a card's buttons, and read every outbound
// message and card as it is now. It works in two styles at once, under the
// two channel IDs the data model knows:
//
//   - "lark": Lark-style cards with buttons;
//   - "dingtalk": DingTalk-style cards without buttons (long-press replies
//     and #n), sent and updated by the card key like a cardBizId.
//
// Each style is an im.Adapter and im.Files (Adapter) and a setup page
// channel provider (Provider: binding with a one-time code, the
// verification on the formal receive path), so 「试一下」 works on this Mac
// alone. With --dev the simulated channel takes the place of the real
// channels, and it answers the setup page's GUI requests (GUI). Without
// --dev nothing here is built.
package devchat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sort"
	"sync"
	"time"

	"agentrelay/internal/card"
	"agentrelay/internal/im"
	"agentrelay/internal/scheduler"
)

// Platform is binding.platform of a devchat binding.
const Platform = "devchat"

// The two styles, by channel ID.
const (
	Lark     im.ID = "lark"
	DingTalk im.ID = "dingtalk"
)

// Identity is the simulated owner and bot of one style.
type Identity struct {
	Channel im.ID  `json:"channel"`
	AppID   string `json:"app_id"`
	Tenant  string `json:"tenant"`
	OwnerID string `json:"owner_id"`
	ChatID  string `json:"chat_id"`
	Buttons bool   `json:"buttons"`
}

// Identities are fixed: a binding made through the setup page, or written
// by a test, uses them.
var Identities = map[im.ID]Identity{
	Lark:     {Channel: Lark, AppID: "devchat-lark", Tenant: "devchat", OwnerID: "ou_devchat_owner", ChatID: "oc_devchat_lark", Buttons: true},
	DingTalk: {Channel: DingTalk, AppID: "devchat-dingtalk", Tenant: "devchat", OwnerID: "devchat_staff_owner", ChatID: "cid_devchat_dingtalk"},
}

// Cards is the card renderer (*card.Notifier): the verification card, the
// welcome text and the card a button click is answered with.
type Cards interface {
	Verify(ctx context.Context, v card.VerifyCard) (card.Delivery, error)
	Text(chat scheduler.Chat, replyTo, text string)
	Latest(ctx context.Context, platformID string) (im.Card, error)
}

// Config wires a Server.
type Config struct {
	DB *sql.DB
	// Cards is the Notifier; it may be set after New with SetCards (the
	// Notifier is built after the channels).
	Cards Cards
	// Addr is the listen address; empty is 127.0.0.1 with a port the
	// system picks. Only loopback addresses are accepted.
	Addr string
	Now  func() time.Time
	// StateFile keeps the simulated chats across restarts of the
	// background (a platform keeps its messages): loaded by New, written
	// by Close. Empty keeps them in memory only.
	StateFile string
	// Logf gets what devchat does: message IDs, kinds and the GUI
	// requests it answers, never texts or file contents.
	Logf func(format string, args ...any)
}

// Server is the simulated channel: the HTTP API, the message store, both
// styles' adapters and setup providers, and the GUI answers.
type Server struct {
	cfg  Config
	ln   net.Listener
	http *http.Server
	now  func() time.Time

	cardsMu sync.RWMutex
	cards   Cards

	adapters  map[im.ID]*Adapter
	providers map[im.ID]*Provider
	gui       *GUI

	mu       sync.Mutex
	seq      int64
	messages []*Message
	byID     map[string]*Message
	byKey    map[string]*Message // outbound idempotency keys, per style: "<channel>/<key>"
	files    map[string][]byte   // resource key or message ID -> bytes
	// failFiles: the next file sends of a style that fail (POST
	// /api/fail), to walk through an upload that does not arrive.
	failFiles map[im.ID]int
	done      chan struct{}
	once      sync.Once
}

// New listens and returns the Server; Run serves the API.
func New(cfg Config) (*Server, error) {
	if cfg.DB == nil {
		return nil, errors.New("devchat: DB is required")
	}
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	addr := cfg.Addr
	if addr == "" {
		addr = "127.0.0.1:0"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, fmt.Errorf("devchat: address %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return nil, fmt.Errorf("devchat: %q is not a loopback address", addr)
	}
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, fmt.Errorf("devchat: listen: %w", err)
	}
	s := &Server{cfg: cfg, ln: ln, now: cfg.Now, cards: cfg.Cards, adapters: map[im.ID]*Adapter{}, providers: map[im.ID]*Provider{},
		byID: map[string]*Message{}, byKey: map[string]*Message{}, files: map[string][]byte{}, done: make(chan struct{})}
	for id, ident := range Identities {
		p := &Provider{s: s, id: ident, trials: map[int64]*trial{}}
		s.providers[id] = p
		s.adapters[id] = &Adapter{s: s, id: ident, prov: p}
	}
	s.gui = newGUI(s)
	s.http = &http.Server{Handler: s.routes(), ReadHeaderTimeout: 10 * time.Second}
	if err := s.load(); err != nil {
		ln.Close()
		return nil, err
	}
	return s, nil
}

// saved is the state file.
type saved struct {
	Seq      int64             `json:"seq"`
	Messages []savedMessage    `json:"messages"`
	Files    map[string][]byte `json:"files"`
}

type savedMessage struct {
	Message
	Key   string    `json:"key,omitempty"`
	Event *im.Event `json:"event,omitempty"`
}

func (s *Server) load() error {
	if s.cfg.StateFile == "" {
		return nil
	}
	data, err := os.ReadFile(s.cfg.StateFile)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("devchat: state: %w", err)
	}
	var st saved
	if err := json.Unmarshal(data, &st); err != nil {
		return fmt.Errorf("devchat: state: %w", err)
	}
	s.seq = st.Seq
	for _, sm := range st.Messages {
		m := sm.Message
		m.key, m.ev = sm.Key, sm.Event
		s.messages = append(s.messages, &m)
		s.byID[m.ID] = &m
		if m.key != "" {
			s.byKey[string(m.Channel)+"/"+m.key] = &m
		}
	}
	for k, v := range st.Files {
		s.files[k] = v
	}
	return nil
}

func (s *Server) save() {
	if s.cfg.StateFile == "" {
		return
	}
	s.mu.Lock()
	st := saved{Seq: s.seq, Files: s.files}
	for _, m := range s.messages {
		st.Messages = append(st.Messages, savedMessage{Message: *m, Key: m.key, Event: m.ev})
	}
	data, err := json.Marshal(st)
	s.mu.Unlock()
	if err == nil {
		tmp := s.cfg.StateFile + ".tmp"
		if err = os.WriteFile(tmp, data, 0o600); err == nil {
			err = os.Rename(tmp, s.cfg.StateFile)
		}
	}
	if err != nil {
		s.logf("devchat: state not saved: %v", err)
	}
}

// SetCards gives the Server the card renderer once it is built.
func (s *Server) SetCards(c Cards) {
	s.cardsMu.Lock()
	s.cards = c
	s.cardsMu.Unlock()
}

func (s *Server) cardsOf() Cards {
	s.cardsMu.RLock()
	defer s.cardsMu.RUnlock()
	return s.cards
}

// Addr is the API's address, 127.0.0.1:<port>.
func (s *Server) Addr() string { return s.ln.Addr().String() }

// URL is the API's base URL.
func (s *Server) URL() string { return "http://" + s.Addr() }

// Adapter returns the style's im.Adapter (also im.Files).
func (s *Server) Adapter(id im.ID) *Adapter { return s.adapters[id] }

// Provider returns the style's setup page channel provider.
func (s *Server) Provider(id im.ID) *Provider { return s.providers[id] }

// GUI answers the setup page's GUI requests.
func (s *Server) GUI() *GUI { return s.gui }

// Run serves the API until ctx is done or Close.
func (s *Server) Run(ctx context.Context) error {
	stop := context.AfterFunc(ctx, s.Close)
	defer stop()
	err := s.http.Serve(s.ln)
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}

// Close stops the API and ends the GUI requests waiting for an answer.
func (s *Server) Close() {
	s.once.Do(func() {
		close(s.done)
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = s.http.Shutdown(ctx)
		_ = s.ln.Close()
		s.save()
	})
}

func (s *Server) logf(format string, args ...any) {
	if s.cfg.Logf != nil {
		s.cfg.Logf(format, args...)
	}
}

// Message is one message in the simulated chats, inbound (from the owner
// or someone else) or outbound (from the bot), as it is now.
type Message struct {
	Seq      int64     `json:"seq"`
	ID       string    `json:"id"` // the platform message ID (DingTalk-style cards: the card key)
	Channel  im.ID     `json:"channel"`
	ChatID   string    `json:"chat_id"`
	From     string    `json:"from"` // owner, other, bot
	Kind     string    `json:"kind"` // text, card, file, callback
	ReplyTo  string    `json:"reply_to,omitempty"`
	Quote    string    `json:"quote,omitempty"` // inbound: the quoted message
	Text     string    `json:"text,omitempty"`
	Card     *CardView `json:"card,omitempty"`
	Revision int       `json:"revision,omitempty"` // updates applied to a card
	File     *FileInfo `json:"file,omitempty"`
	Files    []string  `json:"files,omitempty"`  // inbound: the names of the attached files
	Result   string    `json:"result,omitempty"` // inbound: admitted, or why it was dropped or taken
	At       time.Time `json:"at"`
	key      string
	ev       *im.Event // inbound messages: the event, for a redelivery
}

// CardView is a card's content.
type CardView struct {
	Title    string       `json:"title"`
	Subtitle string       `json:"subtitle,omitempty"`
	Status   string       `json:"status"`
	Body     string       `json:"body"`
	Rows     []RowView    `json:"rows,omitempty"`
	Footer   string       `json:"footer,omitempty"`
	Buttons  []ButtonView `json:"buttons,omitempty"`
}

// RowView is a row of a card's list (im.CardRow).
type RowView struct {
	Text   string      `json:"text"`
	Note   string      `json:"note,omitempty"`
	Button *ButtonView `json:"button,omitempty"`
}

// ButtonView is a card button with its callback value.
type ButtonView struct {
	Text     string `json:"text"`
	Primary  bool   `json:"primary,omitempty"`
	Disabled bool   `json:"disabled,omitempty"`
	Object   string `json:"object"`
	ID       string `json:"id"`
	Option   string `json:"option,omitempty"`
}

// FileInfo is a file message's file.
type FileInfo struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // image or file
	Size int    `json:"size"`
}

func viewOf(c im.Card) *CardView {
	v := &CardView{Title: c.Title, Subtitle: c.Subtitle, Status: c.Status, Body: c.Body, Footer: c.Footer}
	for _, r := range c.Rows {
		rv := RowView{Text: r.Text, Note: r.Note}
		if b := r.Button; b != nil {
			rv.Button = &ButtonView{Text: b.Text, Primary: b.Primary, Disabled: b.Disabled,
				Object: b.Callback.Object, ID: b.Callback.ID, Option: b.Callback.Option}
		}
		v.Rows = append(v.Rows, rv)
	}
	for _, b := range c.Buttons {
		v.Buttons = append(v.Buttons, ButtonView{Text: b.Text, Primary: b.Primary, Disabled: b.Disabled,
			Object: b.Callback.Object, ID: b.Callback.ID, Option: b.Callback.Option})
	}
	return v
}

// add stores m with the next sequence number and an ID when it has none.
// The caller holds s.mu.
func (s *Server) add(m *Message) *Message {
	s.seq++
	m.Seq, m.At = s.seq, s.now()
	if m.ID == "" {
		m.ID = fmt.Sprintf("dc-%s-%d", m.Channel, m.Seq)
	}
	s.messages = append(s.messages, m)
	s.byID[m.ID] = m
	if m.key != "" {
		s.byKey[string(m.Channel)+"/"+m.key] = m
	}
	return m
}

// Messages returns copies of the messages after seq, in order.
func (s *Server) Messages(channel im.ID, after int64) []Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []Message
	for _, m := range s.messages {
		if m.Seq > after && (channel == "" || m.Channel == channel) {
			out = append(out, copyMessage(m))
		}
	}
	return out
}

// Message returns a copy of message id.
func (s *Server) Message(id string) (Message, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	m, ok := s.byID[id]
	if !ok {
		return Message{}, false
	}
	return copyMessage(m), true
}

func copyMessage(m *Message) Message {
	c := *m
	if m.Card != nil {
		cv := *m.Card
		cv.Buttons = append([]ButtonView(nil), m.Card.Buttons...)
		c.Card = &cv
	}
	if m.File != nil {
		f := *m.File
		c.File = &f
	}
	c.Files = append([]string(nil), m.Files...)
	return c
}

// file returns the bytes of a resource or of a file message.
func (s *Server) file(key string) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := s.files[key]
	return b, ok
}

// styles lists the channel IDs in order.
func styles() []im.ID {
	ids := make([]im.ID, 0, len(Identities))
	for id := range Identities {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
