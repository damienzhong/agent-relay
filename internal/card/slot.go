package card

import (
	"context"
	"encoding/json"
	"reflect"
	"time"

	"agentrelay/internal/card/dingtalk"
	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
)

const (
	// progressGap is the least time between a send and the progress update
	// after it.
	progressGap = 20 * time.Second
	// larkKeyWindow is how long after the first attempt a Lark send may be
	// retried with the same uuid: the platform keeps a uuid for an hour.
	larkKeyWindow = 50 * time.Minute
	// giveUp is how long a revision is retried before the card is marked
	// failed.
	giveUp = 24 * time.Hour
	// maxBackoff caps the wait between retries.
	maxBackoff = time.Minute
	// resultTries is how many failed sends give up a result message (its
	// reply then goes into the task card, kiro-bridge's fallback).
	resultTries = 5
)

// slot is a card the Run goroutine knows: its row, its view and its
// delivery.
type slot struct {
	id      int64
	channel im.ID
	chatID  string
	kind    string
	env     *envelope
	card    im.Card // what the wanted revision shows
	desired int64
	sent    int64
	// platform is the card's platform_id: Lark's message_id once sent,
	// DingTalk's cardBizId from before the first send.
	platform  string
	state     string
	inflight  bool
	failures  int
	retryAt   time.Time
	failSince time.Time
	// lastErr is the last failed attempt's error, nil once a send went
	// through: a waiter that gives up says why.
	lastErr  error
	lastSend time.Time
	sends    window
	// uncertain: the last create attempt may or may not have created the
	// card. old: Lark, too old to update.
	uncertain bool
	old       bool
	hooks     []hook
	waiters   []waiter
}

// created reports whether the card is on the platform.
func (s *slot) created() bool { return s.env.SentAt != 0 }

// hook runs once revision rev is on the platform (ok, with the card's
// platform ID) or the card gave up.
type hook struct {
	rev int64
	fn  func(ok bool, platform string)
}

type waitResult struct {
	platform string
	err      error
}

type waiter struct {
	rev int64
	ch  chan waitResult
}

// slotFor returns card id's slot, loading it from the database; id 0
// registers the card with register first (nil: no card).
func (n *Notifier) slotFor(ctx context.Context, id int64, register func() (int64, error)) (*slot, error) {
	if id == 0 {
		if register == nil {
			return nil, errNoCard
		}
		var err error
		if id, err = register(); err != nil {
			return nil, err
		}
	}
	if s := n.slots[id]; s != nil {
		return s, nil
	}
	row, err := loadCard(ctx, n.db, id)
	if err != nil {
		return nil, err
	}
	s := &slot{id: id, channel: im.ID(row.channel), chatID: row.chatID, kind: row.kind, desired: row.desired, sent: row.sent,
		platform: row.platform, state: row.state, env: &envelope{V: 1}}
	if row.content != "" {
		if err := json.Unmarshal([]byte(row.content), s.env); err != nil {
			n.logf("card %d: unreadable content: %v", id, err)
			s.env = &envelope{V: 1}
		}
	}
	if s.env.Key == "" {
		s.env.Key = newKey()
	}
	s.uncertain = s.env.FirstTry != 0 && s.env.SentAt == 0
	s.old = s.state == StateExpired
	if s.desired > 0 {
		s.card = n.render(s)
	}
	n.slots[id] = s
	return s, nil
}

// render draws the slot's view for its platform, screened once more.
func (n *Notifier) render(s *slot) im.Card {
	p := n.pen(s.channel, s.chatID)
	e := s.env
	var c im.Card
	switch {
	case e.Task != nil:
		c = p.task(e.Task)
	case e.Page != nil:
		c = p.page(e.Page)
	case e.Approval != nil:
		c = p.approval(e.Approval)
	case e.Verify != nil:
		c = p.verify(e.Verify)
	case e.Notice != nil:
		c = p.notice(e.Notice)
	case e.Line != nil:
		c = im.Card{Body: e.Line.Text}
	}
	c.Title, c.Body, c.Footer = n.screen(c.Title), n.screen(c.Body), n.screen(c.Footer)
	for i := range c.Buttons {
		c.Buttons[i].Text = n.screen(c.Buttons[i].Text)
	}
	return c
}

// tooBig reports whether c breaks the platform's limit.
func (n *Notifier) tooBig(s *slot, c im.Card) bool {
	if s.env.Line != nil {
		return false
	}
	if s.channel == Lark {
		size, err := lark.BodySize(s.chatID, s.env.Key, c)
		return err != nil || size > lark.MaxBodyBytes
	}
	return dingtalk.Runes(c) > dingtalk.MaxCardRunes
}

// fit makes sure what is sent keeps to the platform's limit: a task card
// that would not (the reply's first page was sized with room to spare,
// so this is a last resort) loses the end of its first page, then of its
// body.
func (n *Notifier) fit(s *slot, c im.Card) im.Card {
	if !n.tooBig(s, c) {
		return c
	}
	n.logf("card %d: over the platform limit, shortened", s.id)
	if v := s.env.Task; v != nil {
		for r := []rune(v.First); len(r) > 0 && n.tooBig(s, c); {
			r = r[:len(r)*3/4]
			v.First = string(r) + "…"
			c = n.render(s)
		}
	}
	for r := []rune(c.Body); len(r) > 0 && n.tooBig(s, c); {
		r = r[:len(r)*3/4]
		c.Body = string(r) + "…"
	}
	return c
}

// want records what the card should show now as a new revision and
// schedules its delivery, unless the card would look the same. progress:
// a progress update (paced); quiet: it only greys out buttons.
func (n *Notifier) want(ctx context.Context, s *slot, progress, quiet bool) {
	c := n.fit(s, n.render(s))
	if s.desired > 0 && reflect.DeepEqual(c, s.card) {
		return
	}
	if s.state == StateUnknown {
		n.logf("card %d: not delivered, its creation is unknown", s.id)
		return
	}
	s.card = c
	s.env.Progress, s.env.Quiet = progress, quiet
	content, err := json.Marshal(s.env)
	if err != nil {
		n.logf("card %d: %v", s.id, err)
		return
	}
	if err := saveWanted(ctx, n.db, s.id, s.desired+1, string(content), ms(n.clock.Now())); err != nil {
		n.logf("card %d: save: %v", s.id, err)
		return
	}
	s.desired++
	s.state, s.failures, s.retryAt, s.failSince = StatePending, 0, time.Time{}, time.Time{}
}

// saveState writes the slot's delivery state and content.
func (n *Notifier) saveState(ctx context.Context, s *slot) {
	content, err := json.Marshal(s.env)
	if err == nil {
		err = saveDelivery(ctx, n.db, s.id, s.sent, s.state, string(content), ms(n.clock.Now()))
	}
	if err != nil {
		n.logf("card %d: save delivery: %v", s.id, err)
	}
}

// settle runs the hooks and answers the waiters a delivery outcome
// concerns: ok, every revision up to sent; otherwise all of them (the
// card gave up).
func (n *Notifier) settle(s *slot, ok bool) {
	hooks := s.hooks[:0]
	for _, h := range s.hooks {
		switch {
		case ok && h.rev <= s.sent:
			go h.fn(true, s.platform)
		case !ok:
			go h.fn(false, s.platform)
		default:
			hooks = append(hooks, h)
		}
	}
	s.hooks = hooks
	waiters := s.waiters[:0]
	for _, w := range s.waiters {
		switch {
		case ok && w.rev <= s.sent:
			w.ch <- waitResult{platform: s.platform}
		case !ok:
			w.ch <- waitResult{platform: s.platform, err: errDelivery(s)}
		default:
			waiters = append(waiters, w)
		}
	}
	s.waiters = waiters
}

// deliveryError is a card given up; err is the last attempt's error (the
// platform's refusal), for errors.As.
type deliveryError struct {
	id  int64
	err error
}

func (e deliveryError) Error() string {
	if e.err == nil {
		return "card: delivery of card " + itoa(e.id) + " failed"
	}
	return "card: delivery of card " + itoa(e.id) + " failed: " + e.err.Error()
}

func (e deliveryError) Unwrap() error { return e.err }

func errDelivery(s *slot) error { return deliveryError{s.id, s.lastErr} }

// depMet reports whether the card's first send may go: its predecessor
// delivered the revision it waits for, or gave up.
func (n *Notifier) depMet(ctx context.Context, s *slot) bool {
	if s.env.After == 0 || s.created() {
		return true
	}
	dep, err := n.slotFor(ctx, s.env.After, nil)
	if err != nil {
		return true
	}
	return dep.sent >= s.env.AfterRev || dep.state == StateFailed || dep.state == StateUnknown || dep.state == StateExpired
}

// depMetCached is depMet without loading anything.
func (n *Notifier) depMetCached(s *slot) bool {
	if s.env.After == 0 || s.created() {
		return true
	}
	dep := n.slots[s.env.After]
	return dep == nil || dep.sent >= s.env.AfterRev || dep.state == StateFailed || dep.state == StateUnknown || dep.state == StateExpired
}

func (n *Notifier) ready(ctx context.Context, s *slot, now time.Time) bool {
	if s.inflight || s.sent >= s.desired || s.state == StateFailed || s.state == StateUnknown {
		return false
	}
	return n.depMet(ctx, s) && !n.readyAt(s, now).After(now)
}

// readyAt is when the slot's next send may go: after its retry wait, a
// second after the previous send for a progress update, and on Lark
// within 5 sends a second per message (a new message: per chat).
func (n *Notifier) readyAt(s *slot, now time.Time) time.Time {
	t := s.retryAt
	if s.env.Progress && !s.lastSend.IsZero() {
		t = later(t, s.lastSend.Add(progressGap))
	}
	if s.channel == Lark {
		if !s.created() || s.env.Line != nil || s.old {
			t = later(t, n.chatWindow(s.chatID).free(now, lark.UpdatesPerSecond))
		} else {
			t = later(t, s.sends.free(now, lark.UpdatesPerSecond))
		}
	}
	return t
}

// evict forgets delivered cards that have been quiet for a while; they are
// loaded again when needed.
func (n *Notifier) evict(now time.Time) {
	if len(n.slots) < 64 {
		return
	}
	for id, s := range n.slots {
		if !s.inflight && s.sent >= s.desired && len(s.hooks) == 0 && len(s.waiters) == 0 && now.Sub(s.lastSend) > 10*time.Second {
			delete(n.slots, id)
		}
	}
}

func backoff(failures int) time.Duration {
	d := time.Second << min(failures-1, 6)
	return min(d, maxBackoff)
}
