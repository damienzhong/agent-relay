package dingtalk

import (
	"context"
	"errors"

	"agentrelay/internal/im"
)

// errNotReceiving answers an admitted message while nothing receives. Robot
// messages are not delivered again (the platform sends them once), so the
// message is lost; this only happens around start and stop.
var errNotReceiving = errors.New("dingtalk: no receiver")

// deliver runs a message through the hooks and the gate and hands an
// admitted one to Receive's handler in its own goroutine, so the platform
// gets its acknowledgement at once. A dropped message is acknowledged too.
func (c *Channel) deliver(ctx context.Context, in Inbound) error {
	if c.runHooks(ctx, in) {
		return nil
	}
	ev, ok, err := c.admit(ctx, in)
	if err != nil || !ok {
		return err
	}
	h := c.handler()
	if h == nil {
		c.logf("dingtalk: app %s: an admitted message arrived while nothing receives", in.ClientID)
		return errNotReceiving
	}
	go h(ev)
	return nil
}

// admit checks in against the effective lines of its app; ev has the
// binding's ID when it was admitted. A database error is returned (and
// logged), so the acknowledgement says it failed.
func (c *Channel) admit(ctx context.Context, in Inbound) (im.Event, bool, error) {
	ev := in.Event
	ls, err := lines(ctx, c.cfg.DB, in.ClientID)
	if err == nil && len(ls) == 0 {
		// No line of this app: check against the others, so the drop is
		// counted as another app's traffic when there is a line.
		ls, err = lines(ctx, c.cfg.DB, "")
	}
	if err != nil {
		c.logf("dingtalk: reading the lines: %v", err)
		return ev, false, err
	}
	b := im.Binding{Channel: ID}
	for _, l := range ls {
		if im.Check(l.binding, ev) == "" {
			b = l.binding
			break
		}
	}
	if b.ID == 0 && len(ls) > 0 {
		b = ls[0].binding // counted under the first line's reason
	}
	ok := c.gate.Admit(b, &ev)
	return ev, ok, nil
}

func (c *Channel) handler() func(im.Event) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.handle
}

func (c *Channel) runHooks(ctx context.Context, in Inbound) bool {
	c.mu.Lock()
	hooks := make([]Hook, 0, len(c.hooks))
	for id := 1; id <= c.hookSeq; id++ {
		if h := c.hooks[id]; h != nil {
			hooks = append(hooks, h)
		}
	}
	c.mu.Unlock()
	for _, h := range hooks {
		if h(ctx, in) {
			return true
		}
	}
	return false
}
