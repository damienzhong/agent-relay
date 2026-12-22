package devchat

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"sync"

	"agentrelay/internal/im"
)

// Adapter is one style of the simulated channel: im.Adapter and im.Files.
type Adapter struct {
	s    *Server
	id   Identity
	prov *Provider
	gate im.Gate

	mu     sync.Mutex
	handle func(im.Event)
}

// ErrNotFound is returned for an update of a message devchat never sent
// (internal/card then sends the card again).
var ErrNotFound = errors.New("devchat: no such message")

// ID implements im.Adapter.
func (a *Adapter) ID() im.ID { return a.id.Channel }

// Receive implements im.Adapter: events the API produces go to handle,
// synchronously, until ctx is done.
func (a *Adapter) Receive(ctx context.Context, handle func(im.Event)) error {
	a.mu.Lock()
	a.handle = handle
	a.mu.Unlock()
	<-ctx.Done()
	a.mu.Lock()
	a.handle = nil
	a.mu.Unlock()
	return nil
}

// Dropped is the gate's count of dropped events by reason.
func (a *Adapter) Dropped() map[string]int { return a.gate.Dropped() }

// Online reports whether Receive runs.
func (a *Adapter) Online() bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.handle != nil
}

// Result codes of deliver besides the im.Drop… reasons.
const (
	ResultAdmitted     = "admitted"
	ResultSetup        = "setup"         // the setup page took it: a one-time code or a verification
	ResultNotReceiving = "not_receiving" // Receive is not running
)

// deliver passes ev through the setup hooks and the owner gate to the
// scheduler, like a real adapter, and returns what happened.
func (a *Adapter) deliver(ctx context.Context, ev im.Event) string {
	if a.prov.take(ctx, ev) {
		return ResultSetup
	}
	b, err := a.binding(ctx)
	if err != nil {
		a.s.logf("devchat %s: binding: %v", a.id.Channel, err)
		return im.DropUnbound
	}
	if !a.gate.Admit(b, &ev) {
		return im.Check(b, ev)
	}
	a.mu.Lock()
	h := a.handle
	a.mu.Unlock()
	if h == nil {
		return ResultNotReceiving
	}
	h(ev)
	return ResultAdmitted
}

// binding reads the style's effective binding: a binding row of this
// channel and app with an effective setup_profile.
func (a *Adapter) binding(ctx context.Context) (im.Binding, error) {
	b := im.Binding{Channel: a.id.Channel}
	err := a.s.cfg.DB.QueryRowContext(ctx, `SELECT b.id, b.app_id, b.tenant_id, b.owner_user_id, b.owner_chat_id
		FROM binding b JOIN setup_profile p ON p.binding_id = b.id AND p.effective = 1
		WHERE b.channel = ? AND b.app_id = ? ORDER BY b.id DESC LIMIT 1`, string(a.id.Channel), a.id.AppID).
		Scan(&b.ID, &b.AppID, &b.Tenant, &b.OwnerID, &b.ChatID)
	if errors.Is(err, sql.ErrNoRows) {
		return im.Binding{Channel: a.id.Channel}, nil
	}
	return b, err
}

// SendText implements im.Outbound. A key that was sent before returns the
// same message, as Lark's uuid does.
func (a *Adapter) SendText(_ context.Context, m im.TextMessage) (im.MessageRef, error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if old := s.byKey[string(a.id.Channel)+"/"+m.Key]; m.Key != "" && old != nil {
		return im.MessageRef{Channel: a.id.Channel, ID: old.ID}, nil
	}
	msg := s.add(&Message{Channel: a.id.Channel, ChatID: m.ChatID, From: "bot", Kind: "text", ReplyTo: m.ReplyTo, Text: m.Text, key: m.Key})
	s.logf("devchat %s: text %s", a.id.Channel, msg.ID)
	return im.MessageRef{Channel: a.id.Channel, ID: msg.ID}, nil
}

// SendCard implements im.Outbound. Lark style: a new message (the same one
// again for a key sent before). DingTalk style: the card key is the
// message ID (cardBizId); sending it again overwrites the card.
func (a *Adapter) SendCard(_ context.Context, m im.CardMessage) (im.MessageRef, error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.byKey[string(a.id.Channel)+"/"+m.Key]
	if m.Key != "" && old != nil {
		if !a.id.Buttons {
			old.Card, old.Revision = viewOf(m.Card), old.Revision+1
		}
		return im.MessageRef{Channel: a.id.Channel, ID: old.ID}, nil
	}
	msg := &Message{Channel: a.id.Channel, ChatID: m.ChatID, From: "bot", Kind: "card", ReplyTo: m.ReplyTo, Card: viewOf(m.Card), key: m.Key}
	if !a.id.Buttons {
		if m.Key == "" {
			return im.MessageRef{}, errors.New("devchat: a DingTalk-style card needs its key (cardBizId)")
		}
		msg.ID, msg.ReplyTo, msg.Card.Buttons = m.Key, "", nil
	}
	s.add(msg)
	s.logf("devchat %s: card %s", a.id.Channel, msg.ID)
	return im.MessageRef{Channel: a.id.Channel, ID: msg.ID}, nil
}

// UpdateCard implements im.Outbound.
func (a *Adapter) UpdateCard(_ context.Context, ref im.MessageRef, c im.Card) error {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	m := s.byID[ref.ID]
	if m == nil || m.Kind != "card" || m.Channel != a.id.Channel {
		return ErrNotFound
	}
	m.Card, m.Revision = viewOf(c), m.Revision+1
	if !a.id.Buttons {
		m.Card.Buttons = nil
	}
	return nil
}

// Download implements im.Files: the bytes of a file the owner attached.
func (a *Adapter) Download(_ context.Context, req im.FileRequest) (io.ReadCloser, error) {
	b, ok := a.s.file(req.Attachment.ResourceKey)
	if !ok {
		return nil, im.ErrFileUnavailable
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

// SendFile implements im.Files: a file message, under ReplyTo when set.
func (a *Adapter) SendFile(_ context.Context, m im.FileMessage) (im.MessageRef, error) {
	s := a.s
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.failFiles[a.id.Channel] > 0 {
		s.failFiles[a.id.Channel]--
		s.logf("devchat %s: file %s refused (simulated upload failure)", a.id.Channel, m.Name)
		return im.MessageRef{}, errors.New("devchat: simulated upload failure")
	}
	msg := s.add(&Message{Channel: a.id.Channel, ChatID: m.ChatID, From: "bot", Kind: "file", ReplyTo: m.ReplyTo,
		File: &FileInfo{Name: m.Name, Kind: m.Kind, Size: len(m.Data)}})
	s.files[msg.ID] = append([]byte(nil), m.Data...)
	s.logf("devchat %s: file %s (%s, %d bytes)", a.id.Channel, msg.ID, m.Kind, len(m.Data))
	return im.MessageRef{Channel: a.id.Channel, ID: msg.ID}, nil
}

// event is an inbound event from the simulated chat.
func (a *Adapter) event(kind im.EventKind, msgID, sender, chat string, group bool) im.Event {
	if sender == "" {
		sender = a.id.OwnerID
	}
	if chat == "" {
		chat = a.id.ChatID
	}
	ct := im.ChatDirect
	if group {
		ct = im.ChatGroup
	}
	if kind == im.EventCallback && !group {
		ct = "" // Lark callbacks carry only open_chat_id
	}
	return im.Event{Kind: kind, Channel: a.id.Channel, AppID: a.id.AppID, Tenant: a.id.Tenant, SenderID: sender, ChatID: chat,
		ChatType: ct, MessageID: msgID, DedupKey: im.DedupKey(a.id.Channel, a.id.AppID, msgID)}
}

func (a *Adapter) String() string { return fmt.Sprintf("devchat(%s)", a.id.Channel) }
