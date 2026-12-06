// Package imtest provides an in-memory channel adapter for tests.
package imtest

import (
	"context"
	"fmt"
	"sync"

	"agentrelay/internal/im"
)

// CardUpdate records one card update made through the fake channel.
type CardUpdate struct {
	Ref  im.MessageRef
	Card im.Card
}

// Channel is a fake adapter bound to Binding. Tests inject platform events
// with Deliver, which runs them through the same Gate a real adapter uses.
type Channel struct {
	id      im.ID
	Binding im.Binding
	Gate    im.Gate

	mu      sync.Mutex
	handle  func(im.Event)
	ready   chan struct{}
	nextRef int
	Texts   []im.TextMessage
	Cards   []im.CardMessage
	Updates []CardUpdate
}

// New returns a fake channel for binding b (b.Channel is the channel ID).
func New(b im.Binding) *Channel {
	return &Channel{id: b.Channel, Binding: b, ready: make(chan struct{})}
}

func (c *Channel) ID() im.ID { return c.id }

func (c *Channel) Receive(ctx context.Context, handle func(im.Event)) error {
	c.mu.Lock()
	c.handle = handle
	c.mu.Unlock()
	close(c.ready)
	<-ctx.Done()
	return ctx.Err()
}

// Deliver waits until Receive is running, then hands ev to the handler if
// the gate admits it. It reports whether ev was admitted.
func (c *Channel) Deliver(ctx context.Context, ev im.Event) (bool, error) {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return false, ctx.Err()
	}
	if !c.Gate.Admit(c.Binding, &ev) {
		return false, nil
	}
	c.mu.Lock()
	h := c.handle
	c.mu.Unlock()
	h(ev)
	return true, nil
}

func (c *Channel) SendText(_ context.Context, m im.TextMessage) (im.MessageRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextRef++
	c.Texts = append(c.Texts, m)
	return im.MessageRef{Channel: c.id, ID: fmt.Sprintf("%s-msg-%d", c.id, c.nextRef)}, nil
}

func (c *Channel) SendCard(_ context.Context, m im.CardMessage) (im.MessageRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextRef++
	c.Cards = append(c.Cards, m)
	return im.MessageRef{Channel: c.id, ID: fmt.Sprintf("%s-card-%d", c.id, c.nextRef)}, nil
}

func (c *Channel) UpdateCard(_ context.Context, ref im.MessageRef, card im.Card) error {
	if ref.Channel != c.id {
		return fmt.Errorf("imtest: card %v does not belong to channel %q", ref, c.id)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Updates = append(c.Updates, CardUpdate{Ref: ref, Card: card})
	return nil
}

// Snapshot returns copies of what was sent.
func (c *Channel) Snapshot() (texts []im.TextMessage, cards []im.CardMessage, updates []CardUpdate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]im.TextMessage(nil), c.Texts...), append([]im.CardMessage(nil), c.Cards...),
		append([]CardUpdate(nil), c.Updates...)
}
