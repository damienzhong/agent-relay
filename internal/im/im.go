// Package im defines the channel side of AgentRelay: IM adapters that receive
// verified direct messages and deliver task cards. Adapters never reference a
// concrete executor.
package im

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// ID identifies a channel adapter, for example "lark" or "dingtalk".
type ID string

// DirectMessage is a normalized private message that the adapter has already
// attributed to the bound owner.
type DirectMessage struct {
	Channel   ID
	EventID   string // platform event or message key used for deduplication
	MessageID string
	ChatID    string
	SenderID  string
	Text      string
}

// CardState is the task state shown on a card.
type CardState string

const (
	CardQueued    CardState = "queued"
	CardRunning   CardState = "running"
	CardSucceeded CardState = "succeeded"
	CardFailed    CardState = "failed"
	CardCancelled CardState = "cancelled"
)

// Card is the redacted task view delivered to the source chat.
type Card struct {
	TaskID  string
	State   CardState
	Summary string
}

// CardRef identifies a card that an adapter has sent, so later updates target
// the same card.
type CardRef struct {
	Channel ID
	ID      string
}

// Adapter is implemented by every IM channel.
type Adapter interface {
	ID() ID
	// Receive blocks, delivering verified direct messages to handle until ctx
	// is done or the connection fails.
	Receive(ctx context.Context, handle func(DirectMessage)) error
	SendCard(ctx context.Context, chatID string, card Card) (CardRef, error)
	UpdateCard(ctx context.Context, ref CardRef, card Card) error
}

// Registry holds the channel adapters registered at startup.
type Registry struct {
	mu       sync.RWMutex
	adapters map[ID]Adapter
}

func NewRegistry() *Registry {
	return &Registry{adapters: map[ID]Adapter{}}
}

func (r *Registry) Register(a Adapter) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.adapters[a.ID()]; ok {
		return fmt.Errorf("im: channel %q already registered", a.ID())
	}
	r.adapters[a.ID()] = a
	return nil
}

func (r *Registry) Get(id ID) (Adapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	a, ok := r.adapters[id]
	return a, ok
}

func (r *Registry) IDs() []ID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]ID, 0, len(r.adapters))
	for id := range r.adapters {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
