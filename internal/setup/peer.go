package setup

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode/utf8"

	"agentrelay/internal/peer"
)

// peerAPI is 另一台电脑 (两台电脑平级, v29). GET reads the cards the other
// computer waits on (?bots=1 lists the bots it can be, ?fresh=1 reads
// again now); POST connects it, disconnects it, taps a button of one of
// its cards or says something to it. Everything goes through the owner's
// private chat with the other computer's bot, as the owner (lark-cli).
const peerAPI = "/api/console/peer"

// peerFresh is how long the waiting cards are kept before Lark is read
// again.
const peerFresh = 20 * time.Second

// PeerView is 另一台电脑 for the console.
type PeerView struct {
	Set    bool        `json:"set"`
	Name   string      `json:"name,omitempty"`
	Bot    string      `json:"bot,omitempty"`
	Items  []peer.Card `json:"items"`
	At     int64       `json:"at,omitempty"` // ms, when Lark was read
	Error  string      `json:"error,omitempty"`
	Kind   string      `json:"kind,omitempty"` // the error's: nocli, login, scope, lark
	Bots   []peer.Bot  `json:"bots,omitempty"`
	Notice string      `json:"notice,omitempty"`
}

// PeerRequest is a POST of 另一台电脑.
type PeerRequest struct {
	Op        string `json:"op"` // connect, disconnect, tap, say
	ChatID    string `json:"chat_id,omitempty"`
	Name      string `json:"name,omitempty"`
	MessageID string `json:"message_id,omitempty"`
	Button    string `json:"button,omitempty"`
	Text      string `json:"text,omitempty"`
}

func (s *Service) peerClient() peer.Client {
	if s.cfg.Peer != nil {
		return peer.Client{Run: s.cfg.Peer}
	}
	path := s.loginPath() + ":/usr/bin:/bin:/usr/sbin:/sbin"
	return peer.Client{Run: peer.Exec(peer.CLI(path), path)}
}

func (s *Service) peerSetting() *PeerSetting {
	var p *PeerSetting
	s.state.read(func(x *persisted) {
		if x.Settings.Peer != nil {
			c := *x.Settings.Peer
			p = &c
		}
	})
	return p
}

// ownChats are this computer's own private chats with its bots: never the
// other computer.
func (s *Service) ownChats(ctx context.Context) map[string]bool {
	out := map[string]bool{}
	rows, err := s.db.QueryContext(ctx, `SELECT owner_chat_id FROM binding WHERE channel = 'lark' AND owner_chat_id IS NOT NULL`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var c string
		if rows.Scan(&c) == nil && c != "" {
			out[c] = true
		}
	}
	return out
}

// Peer is 另一台电脑: the cards it waits on, read again when older than
// peerFresh or when fresh is set.
func (s *Service) Peer(ctx context.Context, fresh bool) PeerView {
	p := s.peerSetting()
	if p == nil {
		return PeerView{Items: []peer.Card{}}
	}
	s.mu.Lock()
	if c := s.peerCache; c != nil && !fresh && s.now().Sub(s.peerAt) < peerFresh && c.Name == p.Name && c.Bot == p.Bot {
		v := *c
		s.mu.Unlock()
		return v
	}
	s.mu.Unlock()
	v := PeerView{Set: true, Name: p.Name, Bot: p.Bot, Items: []peer.Card{}}
	cards, err := s.peerClient().Cards(ctx, p.ChatID, 50)
	if err != nil {
		v.Error, v.Kind = peerError(err)
		s.logf("peer: reading the other computer's chat: %v", detail(err))
	} else {
		v.Items = peer.Waiting(cards)
		v.At = s.now().UnixMilli()
	}
	s.mu.Lock()
	s.peerCache, s.peerAt = &v, s.now()
	s.mu.Unlock()
	return v
}

// PeerBots are the bots the other computer can be.
func (s *Service) PeerBots(ctx context.Context) PeerView {
	v := s.Peer(ctx, false)
	own := s.ownChats(ctx)
	bots, err := s.peerClient().Bots(ctx, "")
	if err != nil {
		v.Error, v.Kind = peerError(err)
		return v
	}
	v.Bots = []peer.Bot{}
	for _, b := range bots {
		if !own[b.ChatID] {
			v.Bots = append(v.Bots, b)
		}
	}
	return v
}

// PeerDo connects or disconnects the other computer, taps a button of one
// of its waiting cards (a reply 「点了「<按钮>」」) or says something to it.
func (s *Service) PeerDo(ctx context.Context, r PeerRequest) (PeerView, error) {
	c := s.peerClient()
	switch r.Op {
	case "connect":
		if s.ownChats(ctx)[r.ChatID] {
			return PeerView{}, ErrWorkspace{"这是这台电脑自己的机器人，选另一台电脑的。"}
		}
		bots, err := c.Bots(ctx, "")
		if err != nil {
			t, _ := peerError(err)
			return PeerView{}, ErrWorkspace{t}
		}
		var bot *peer.Bot
		for i := range bots {
			if bots[i].ChatID == r.ChatID {
				bot = &bots[i]
			}
		}
		if bot == nil {
			return PeerView{}, ErrWorkspace{"没找到这个机器人的私聊，刷新列表再选一次。"}
		}
		name := strings.Join(strings.Fields(r.Name), " ")
		if name == "" {
			name = "另一台电脑"
		}
		if utf8.RuneCountInString(name) > 20 {
			return PeerView{}, ErrWorkspace{"名字最多 20 个字。"}
		}
		ps := &PeerSetting{Name: name, Bot: bot.Name, ChatID: bot.ChatID}
		if err := s.state.update(func(p *persisted) { p.Settings.Peer = ps }); err != nil {
			return PeerView{}, err
		}
		s.logf("peer: connected to the other computer's bot")
		v := s.Peer(ctx, true)
		v.Notice = "连上了「" + name + "」。它等你处理的卡片会出现在「等你拍板」里。"
		return v, nil
	case "disconnect":
		if err := s.state.update(func(p *persisted) { p.Settings.Peer = nil }); err != nil {
			return PeerView{}, err
		}
		s.mu.Lock()
		s.peerCache = nil
		s.mu.Unlock()
		return PeerView{Items: []peer.Card{}, Notice: "已断开。另一台电脑上的 AgentRelay 照常干活，手机上照样能控制它。"}, nil
	case "tap", "say":
	default:
		return PeerView{}, ErrWorkspace{"不支持这个操作。"}
	}
	p := s.peerSetting()
	if p == nil {
		return PeerView{}, ErrWorkspace{"还没有连另一台电脑，先在「设置 → 通用」里连上。"}
	}
	text := strings.TrimSpace(r.Text)
	if r.Op == "tap" {
		if !peer.ValidButton(r.Button) {
			return PeerView{}, ErrWorkspace{"没有这个按钮。"}
		}
		text = peer.TapText(r.Button)
	} else if text == "" || utf8.RuneCountInString(text) > 2000 {
		return PeerView{}, ErrWorkspace{"写一句话再发，最多 2000 字。"}
	}
	if r.MessageID == "" {
		if r.Op == "tap" {
			return PeerView{}, ErrWorkspace{"没有这张卡片。"}
		}
		if err := c.Send(ctx, p.ChatID, text); err != nil {
			t, _ := peerError(err)
			return PeerView{}, ErrWorkspace{t}
		}
	} else {
		// The card as it is now, from this chat: a tap only while it still
		// waits and the button is there and enabled.
		cd, err := c.Card(ctx, r.MessageID)
		if err != nil {
			t, _ := peerError(err)
			return PeerView{}, ErrWorkspace{t}
		}
		if cd.ChatID != p.ChatID {
			return PeerView{}, ErrWorkspace{"这张卡片不是另一台电脑发来的。"}
		}
		if r.Op == "tap" && (!cd.Waiting() || !cd.Tappable(r.Button)) {
			s.Peer(ctx, true)
			return PeerView{}, ErrWorkspace{"这一步已经处理过了（可能在手机上点过），页面已刷新。"}
		}
		if err := c.Reply(ctx, r.MessageID, text); err != nil {
			t, _ := peerError(err)
			return PeerView{}, ErrWorkspace{t}
		}
	}
	s.logf("peer: %s sent to the other computer", r.Op)
	v := s.Peer(ctx, true)
	if r.Op == "tap" {
		v.Notice = "已替你在「" + p.Name + "」上点了「" + r.Button + "」。那台电脑开着时马上就办，关着时等它开机再办。"
	} else {
		v.Notice = "已发给「" + p.Name + "」。它的回复会出现在手机 Lark 里，要你处理的也会出现在这里。"
	}
	return v, nil
}

// peerError is the owner's words for a peer error and its kind.
func peerError(err error) (string, string) {
	var e *peer.Error
	if errors.As(err, &e) {
		return e.Text, e.Kind
	}
	return "读不到另一台电脑的消息，过一会儿再试。", "lark"
}

// detail is what goes to the log: lark-cli's own words when it has them.
func detail(err error) string {
	var e *peer.Error
	if errors.As(err, &e) && e.Detail != "" {
		return e.Kind + ": " + e.Detail
	}
	return err.Error()
}

func (s *Server) peer(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	switch r.Method {
	case http.MethodGet:
		q := r.URL.Query()
		if q.Get("bots") != "" {
			writeJSON(w, http.StatusOK, s.svc.PeerBots(ctx))
			return
		}
		writeJSON(w, http.StatusOK, s.svc.Peer(ctx, q.Get("fresh") != ""))
	case http.MethodPost:
		var c PeerRequest
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10))
		dec.DisallowUnknownFields()
		if dec.Decode(&c) != nil || dec.Decode(new(any)) != io.EOF {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "请求无效，请刷新页面后重试。"})
			return
		}
		v, err := s.svc.PeerDo(ctx, c)
		var we ErrWorkspace
		switch {
		case errors.As(err, &we):
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": we.Reason})
		case err != nil:
			s.svc.logf("peer: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "没有成功，再试一次。"})
		default:
			writeJSON(w, http.StatusOK, v)
		}
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]string{"error": "不支持这个操作。"})
	}
}
