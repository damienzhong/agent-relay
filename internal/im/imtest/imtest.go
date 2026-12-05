// Package imtest provides an in-memory channel adapter for tests.
package imtest

import (
	"context"
	"fmt"
	"sync"

	"agentrelay/internal/im"
)

// CardUpdate records one card write made through the fake channel.
type CardUpdate struct {
	Ref  im.CardRef
	Card im.Card
}

// Channel is a fake adapter. Tests inject messages with Deliver.
type Channel struct {
	id im.ID

	mu      sync.Mutex
	handle  func(im.DirectMessage)
	ready   chan struct{}
	nextRef int
	Sent    []CardUpdate
	Updates []CardUpdate
}

func New(id im.ID) *Channel {
	return &Channel{id: id, ready: make(chan struct{})}
}

func (c *Channel) ID() im.ID { return c.id }

func (c *Channel) Receive(ctx context.Context, handle func(im.DirectMessage)) error {
	c.mu.Lock()
	c.handle = handle
	c.mu.Unlock()
	close(c.ready)
	<-ctx.Done()
	return ctx.Err()
}

// Deliver waits until Receive is running, then passes msg to the handler.
func (c *Channel) Deliver(ctx context.Context, msg im.DirectMessage) error {
	select {
	case <-c.ready:
	case <-ctx.Done():
		return ctx.Err()
	}
	msg.Channel = c.id
	c.mu.Lock()
	h := c.handle
	c.mu.Unlock()
	h(msg)
	return nil
}

func (c *Channel) SendCard(_ context.Context, chatID string, card im.Card) (im.CardRef, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.nextRef++
	ref := im.CardRef{Channel: c.id, ID: fmt.Sprintf("%s-card-%d", c.id, c.nextRef)}
	c.Sent = append(c.Sent, CardUpdate{Ref: ref, Card: card})
	return ref, nil
}

func (c *Channel) UpdateCard(_ context.Context, ref im.CardRef, card im.Card) error {
	if ref.Channel != c.id {
		return fmt.Errorf("imtest: card %v does not belong to channel %q", ref, c.id)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.Updates = append(c.Updates, CardUpdate{Ref: ref, Card: card})
	return nil
}

// Snapshot returns copies of the sent cards and updates.
func (c *Channel) Snapshot() (sent, updates []CardUpdate) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return append([]CardUpdate(nil), c.Sent...), append([]CardUpdate(nil), c.Updates...)
}
