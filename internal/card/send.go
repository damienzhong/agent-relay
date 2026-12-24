package card

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// Delivery operations.
const (
	opCreate    = "create"    // SendCard
	opReconcile = "reconcile" // DingTalk: UpdateCard by cardBizId after an unsure create
	opUpdate    = "update"    // UpdateCard
	opText      = "text"      // SendText: a one-line message
	opFallback  = "fallback"  // Lark: SendText instead of updating a card older than 14 days
)

// result is what a send goroutine reports.
type result struct {
	slot *slot
	text *textJob
	rev  int64
	op   string
	ref  im.MessageRef
	err  error
}

// errNoChannel is a send attempted while the channel has no sender.
var errNoChannel = errors.New("card: channel not connected")

// start sends the slot's wanted revision in a goroutine.
func (n *Notifier) start(ctx context.Context, s *slot, now time.Time) {
	op := n.plan(ctx, s, now)
	switch {
	case op == "":
		return
	case op == opCreate && s.channel == Lark && s.env.FirstTry != 0 && now.Sub(time.UnixMilli(s.env.FirstTry)) > larkKeyWindow:
		// Lark keeps a send's uuid for an hour: a new send now could make a
		// second card.
		s.state = StateUnknown
		n.saveState(ctx, s)
		n.logf("card %d: creation unknown and the send's key expired; not sent again", s.id)
		n.settle(s, false)
		return
	}
	if op == opCreate || op == opReconcile {
		if s.env.FirstTry == 0 {
			s.env.FirstTry = ms(now)
			n.saveState(ctx, s)
		}
		if s.channel == DingTalk && s.platform == "" {
			// The cardBizId is the card's platform ID before the first send,
			// so a retry and a restart use the same one.
			if err := n.store.SetCardPlatformID(ctx, s.id, s.env.Key); err != nil {
				n.logf("card %d: platform id: %v", s.id, err)
				s.retryAt = now.Add(time.Second)
				return
			}
			s.platform = s.env.Key
		}
	}
	rev, c, env := s.desired, s.card, *s.env
	ref := im.MessageRef{Channel: s.channel, ID: s.platform}
	replyTo := n.replyTo(ctx, s)
	text, key := "", env.Key
	switch op {
	case opText:
		text = c.Body
	case opFallback:
		text = n.fallbackText(s)
		replyTo = s.platform
		key = fallbackKey(env.Key, rev)
	}
	out := n.cfg.Outbound(s.channel)
	s.inflight = true
	n.mu.Lock()
	n.inflight++
	n.mu.Unlock()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		r := result{slot: s, rev: rev, op: op}
		switch {
		case out == nil:
			r.err = errNoChannel
		case op == opCreate:
			r.ref, r.err = out.SendCard(ctx, im.CardMessage{ChatID: s.chatID, ReplyTo: replyTo, Key: env.Key, Card: c})
		case op == opReconcile:
			r.err = out.UpdateCard(ctx, im.MessageRef{Channel: s.channel, ID: env.Key}, c)
			r.ref = im.MessageRef{Channel: s.channel, ID: env.Key}
		case op == opUpdate:
			r.err = out.UpdateCard(ctx, ref, c)
		default:
			r.ref, r.err = out.SendText(ctx, im.TextMessage{ChatID: s.chatID, ReplyTo: replyTo, Key: key, Text: text})
		}
		n.report(r)
	}()
}

// fallbackKey is the idempotency key of the text a Lark card older than 14
// days gets instead of revision rev: another key than the card's own send
// (that one belongs to the card), the same on every retry of the revision.
// A card key (36 characters) and a revision stay within Lark's 50
// characters for a uuid.
func fallbackKey(cardKey string, rev int64) string {
	return cardKey + "-" + strconv.FormatInt(rev, 10)
}

// plan picks the slot's next operation; "" when there is nothing to send
// (a Lark card too old to update whose change only greys out buttons).
func (n *Notifier) plan(ctx context.Context, s *slot, now time.Time) string {
	switch {
	case s.env.Line != nil:
		return opText
	case !s.created() && s.channel == DingTalk && s.uncertain:
		return opReconcile
	case !s.created():
		return opCreate
	case s.channel == Lark && !s.old && now.Sub(time.UnixMilli(s.env.SentAt)) >= lark.UpdateWindow:
		s.old = true
	}
	if s.old {
		if s.env.Quiet {
			s.sent, s.state = s.desired, StateExpired
			n.saveState(ctx, s)
			n.settle(s, true)
			return ""
		}
		return opFallback
	}
	return opUpdate
}

// replyTo is the platform message the slot's first send answers.
func (n *Notifier) replyTo(ctx context.Context, s *slot) string {
	if s.env.ReplyCard == 0 {
		return s.env.ReplyTo
	}
	if dep, err := n.slotFor(ctx, s.env.ReplyCard, nil); err == nil && dep.created() {
		return dep.platform
	}
	return s.env.ReplyTo
}

// fallbackText is the text reply a Lark card older than 14 days gets
// instead of its update.
func (n *Notifier) fallbackText(s *slot) string {
	number := int64(0)
	switch e := s.env; {
	case e.Task != nil:
		number = e.Task.Number
	case e.Approval != nil:
		number = e.Approval.Number
	case e.Page != nil:
		number = e.Page.Number
	}
	head := s.card.Title
	if number != 0 {
		head = fmt.Sprintf("#%d %s", number, head)
	}
	return n.screen(head + "（这张卡片发出已超过 14 天，不能再更新，改发这条消息）")
}

func (n *Notifier) report(r result) {
	n.mu.Lock()
	n.idle = false
	n.mu.Unlock()
	select {
	case n.results <- r:
	case <-n.done:
	}
}

// handle takes a send's outcome.
func (n *Notifier) handle(ctx context.Context, r result) {
	n.mu.Lock()
	n.inflight--
	n.mu.Unlock()
	now := n.clock.Now()
	if r.text != nil {
		n.handleText(r, now)
		return
	}
	s := r.slot
	s.inflight = false
	if r.err == nil {
		n.delivered(ctx, s, r, now)
		return
	}
	n.failed(ctx, s, r, now)
}

func (n *Notifier) delivered(ctx context.Context, s *slot, r result, now time.Time) {
	s.lastSend = now
	s.sends.add(now)
	if s.channel == Lark && r.op != opUpdate {
		n.chatWindow(s.chatID).add(now)
	}
	if r.op == opCreate || r.op == opReconcile || r.op == opText {
		if s.env.SentAt == 0 {
			s.env.SentAt = ms(now)
		}
		// DingTalk cards keep their cardBizId as the platform ID.
		if id := r.ref.ID; id != "" && id != s.platform && (s.channel == Lark || r.op == opText) {
			if err := n.store.SetCardPlatformID(ctx, s.id, id); err != nil {
				n.logf("card %d: platform id: %v", s.id, err)
			} else {
				s.platform = id
			}
		}
	}
	s.uncertain, s.failures, s.retryAt, s.failSince, s.lastErr = false, 0, time.Time{}, time.Time{}, nil
	if r.rev > s.sent {
		s.sent = r.rev
	}
	switch {
	case s.old:
		s.state = StateExpired
	case s.sent >= s.desired:
		s.state = StateSent
	default:
		s.state = StatePending
	}
	n.saveState(ctx, s)
	n.settle(s, true)
}

// Errors from an im.Outbound may say more by having these methods (the
// adapters of tasks 16 and 17 implement them where the platform tells):
// Permanent, the platform refused the request and a retry cannot succeed
// (bad content, recalled message, missing permission); TooOld, Lark
// 230031, the message is older than 14 days; RetryAfter, a rate limit
// (Lark 230020) with the wait. Any other error is temporary and, for a
// create, leaves it unknown whether the card was made.
type (
	permanentError  interface{ Permanent() bool }
	tooOldError     interface{ TooOld() bool }
	retryAfterError interface{ RetryAfter() time.Duration }
)

func (n *Notifier) failed(ctx context.Context, s *slot, r result, now time.Time) {
	var perm permanentError
	var old tooOldError
	var wait retryAfterError
	s.lastErr = r.err
	switch {
	case r.op == opReconcile:
		// The card is not there (or the platform did not answer): send it
		// again with the same cardBizId.
		s.uncertain = false
		s.retryAt = now
		return
	case s.channel == Lark && r.op == opUpdate && errors.As(r.err, &old) && old.TooOld():
		s.old = true
		s.retryAt = now
		n.logf("card %d: too old to update", s.id)
		return
	case errors.As(r.err, &perm) && perm.Permanent():
		s.state = StateFailed
		n.saveState(ctx, s)
		n.logf("card %d: %s refused: %v", s.id, r.op, r.err)
		n.settle(s, false)
		return
	}
	switch r.op {
	case opCreate:
		s.uncertain = true
	case opReconcile:
		s.uncertain = false // the card is not there: send it again, same cardBizId
	}
	s.failures++
	if s.failSince.IsZero() {
		s.failSince = now
	}
	d := backoff(s.failures)
	if errors.As(r.err, &wait) && wait.RetryAfter() > 0 {
		d = wait.RetryAfter()
	}
	s.retryAt = now.Add(d)
	if s.kind == task.CardReminder && s.failures >= resultTries || now.Sub(s.failSince) > giveUp {
		s.state = StateFailed
		n.saveState(ctx, s)
		n.logf("card %d: gave up after a day of failures", s.id)
		n.settle(s, false)
		return
	}
	if s.state != StateRetrying {
		s.state = StateRetrying
		n.saveState(ctx, s)
	}
	n.logf("card %d: %s failed, retry in %s", s.id, r.op, d)
}

// textJob is a text reply being sent, page by page. Text replies are not
// cards: they are retried for a while and not kept across a restart.
type textJob struct {
	channel im.ID
	chatID  string
	replyTo string
	pages   []string
	// card is a Lark command reply drawn as a card (applyReply): sent
	// instead of the one page.
	card *im.Card
	// keys are the pages' idempotency keys: a retry of a page sends the
	// same key (Lark uuid), so an unsure send does not post it twice.
	keys     []string
	next     int
	inflight bool
	failures int
	retryAt  time.Time
	first    time.Time
	// team: the collaboration task of a team notice; its message id is
	// recorded (team_card_msg) for replies quoting it.
	team int64
}

// textGiveUp is how long a text reply is retried.
const textGiveUp = 10 * time.Minute

func (n *Notifier) textReadyAt(j *textJob, now time.Time) time.Time {
	t := j.retryAt
	if j.channel == Lark {
		t = later(t, n.chatWindow(j.chatID).free(now, lark.UpdatesPerSecond))
	}
	return t
}

func (n *Notifier) startText(ctx context.Context, j *textJob, now time.Time) {
	out := n.cfg.Outbound(j.channel)
	m := im.TextMessage{ChatID: j.chatID, ReplyTo: j.replyTo, Key: j.keys[j.next], Text: j.pages[j.next]}
	j.inflight = true
	n.mu.Lock()
	n.inflight++
	n.mu.Unlock()
	n.wg.Add(1)
	go func() {
		defer n.wg.Done()
		r := result{text: j, op: opText}
		switch {
		case out == nil:
			r.err = errNoChannel
		case j.card != nil:
			r.ref, r.err = out.SendCard(ctx, im.CardMessage{ChatID: m.ChatID, ReplyTo: m.ReplyTo, Key: m.Key, Card: *j.card})
		default:
			r.ref, r.err = out.SendText(ctx, m)
		}
		n.report(r)
	}()
}

func (n *Notifier) handleText(r result, now time.Time) {
	j := r.text
	j.inflight = false
	if r.err == nil {
		if j.channel == Lark {
			n.chatWindow(j.chatID).add(now)
		}
		if j.team != 0 && r.ref.ID != "" && n.db != nil {
			if _, err := n.db.Exec("INSERT OR IGNORE INTO team_card_msg(platform_id,task_id,at) VALUES(?,?,?)", r.ref.ID, j.team, now.UnixMilli()); err != nil {
				n.logf("card: team card: %v", err)
			}
		}
		j.next++
		j.failures, j.retryAt = 0, time.Time{}
	} else {
		var perm permanentError
		j.failures++
		j.retryAt = now.Add(backoff(j.failures))
		if errors.As(r.err, &perm) && perm.Permanent() || now.Sub(j.first) > textGiveUp {
			n.logf("card: text reply dropped: %v", r.err)
			j.next = len(j.pages)
		}
	}
	if j.next >= len(j.pages) {
		keep := n.texts[:0]
		for _, x := range n.texts {
			if x != j {
				keep = append(keep, x)
			}
		}
		n.texts = keep
	}
}
