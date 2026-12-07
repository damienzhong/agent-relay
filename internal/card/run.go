package card

import (
	"context"
	"errors"
	"time"
)

// Run applies the intents and delivers the cards until ctx is done. It
// first resumes the cards a previous run did not finish delivering (same
// key, same revision; nothing is run or asked again). In-flight sends are
// cancelled with ctx; their cards stay undelivered for the next Run.
func (n *Notifier) Run(ctx context.Context) error {
	n.mu.Lock()
	if n.running {
		n.mu.Unlock()
		return errors.New("card: Run is already running")
	}
	n.running = true
	n.mu.Unlock()
	defer func() {
		close(n.done)
		n.wg.Wait()
	}()
	n.resume(ctx)
	for {
		n.mu.Lock()
		items := n.queue
		n.queue = nil
		n.mu.Unlock()
		for _, it := range items {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			n.apply(ctx, it)
		}
		now := n.clock.Now()
		n.pump(ctx, now)
		next := n.nextWake(now)
		// Arm the timer before reporting idle: a clock that moves after
		// idle is visible must not push the deadline past next.
		var timer Timer
		var fire <-chan time.Time
		if !next.IsZero() {
			timer = n.clock.NewTimer(next.Sub(now))
			fire = timer.C()
		}
		n.mu.Lock()
		if len(n.queue) > 0 {
			n.mu.Unlock()
			if timer != nil {
				timer.Stop()
			}
			continue
		}
		n.idle, n.next = true, next
		n.mu.Unlock()
		select {
		case <-ctx.Done():
			if timer != nil {
				timer.Stop()
			}
			return ctx.Err()
		case <-n.wake:
		case r := <-n.results:
			n.handle(ctx, r)
		case <-fire:
		}
		if timer != nil {
			timer.Stop()
		}
		n.mu.Lock()
		n.idle = false
		n.mu.Unlock()
	}
}

// Drain waits until Run has applied every intent and no delivery is in
// flight or waiting for the clock, or until ctx ends: the background's stop
// calls it after the scheduler's Shutdown and before the channels close,
// so the last card updates (后台停止了) still go out. What is left is resumed
// by the next Run.
func (n *Notifier) Drain(ctx context.Context) error {
	for {
		n.mu.Lock()
		quiet := n.idle && len(n.queue) == 0 && n.inflight == 0 && n.next.IsZero()
		n.mu.Unlock()
		if quiet {
			return nil
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// settled reports whether Run has nothing to do before the clock moves or
// a new intent arrives: tests wait for it.
func (n *Notifier) settled() bool {
	n.mu.Lock()
	defer n.mu.Unlock()
	return n.idle && len(n.queue) == 0 && n.inflight == 0 && (n.next.IsZero() || n.next.After(n.clock.Now()))
}

// resume loads the cards with an undelivered revision.
func (n *Notifier) resume(ctx context.Context) {
	ids, err := undelivered(ctx, n.db)
	if err != nil {
		n.logf("card: undelivered cards: %v", err)
		return
	}
	for _, id := range ids {
		if _, err := n.slotFor(ctx, id, nil); err != nil {
			n.logf("card %d: %v", id, err)
		}
	}
}

// pump starts every delivery that may go at now. nextWake takes the same
// now, so a delivery that becomes due in between is not missed.
func (n *Notifier) pump(ctx context.Context, now time.Time) {
	for _, s := range n.slots {
		if n.ready(ctx, s, now) {
			n.start(ctx, s, now)
		}
	}
	for _, j := range n.texts {
		if !j.inflight && j.next < len(j.pages) && !n.textReadyAt(j, now).After(now) {
			n.startText(ctx, j, now)
		}
	}
	n.evict(now)
}

// nextWake is the earliest moment a waiting delivery may go, zero when
// none waits for the clock.
func (n *Notifier) nextWake(now time.Time) time.Time {
	var next time.Time
	soonest := func(t time.Time) {
		if t.After(now) && (next.IsZero() || t.Before(next)) {
			next = t
		}
	}
	for _, s := range n.slots {
		if s.inflight || s.sent >= s.desired || s.state == StateFailed || s.state == StateUnknown || !n.depMetCached(s) {
			continue
		}
		soonest(n.readyAt(s, now))
	}
	for _, j := range n.texts {
		if !j.inflight && j.next < len(j.pages) {
			soonest(n.textReadyAt(j, now))
		}
	}
	return next
}

// window is the recent sends of one Lark message or into one Lark chat.
type window struct{ sends []time.Time }

func (w *window) prune(now time.Time) {
	keep := w.sends[:0]
	for _, t := range w.sends {
		if now.Sub(t) < time.Second {
			keep = append(keep, t)
		}
	}
	w.sends = keep
}

func (w *window) add(now time.Time) {
	w.prune(now)
	w.sends = append(w.sends, now)
}

// free is when the next send keeps to UpdatesPerSecond within any second,
// zero when it may go now.
func (w *window) free(now time.Time, perSecond int) time.Time {
	w.prune(now)
	if len(w.sends) < perSecond {
		return time.Time{}
	}
	return w.sends[len(w.sends)-perSecond].Add(time.Second)
}

func (n *Notifier) chatWindow(chatID string) *window {
	w := n.windows[chatID]
	if w == nil {
		w = &window{}
		n.windows[chatID] = w
	}
	return w
}

func later(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}
