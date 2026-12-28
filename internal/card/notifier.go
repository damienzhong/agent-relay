// Package card turns the scheduler's intents into cards and text replies
// and delivers them (task 12, design「卡片」): it implements
// scheduler.Notifier.
//
// What a card shows is drawn here from a platform-neutral view (five task
// card states, continuation pages, approval, conflict and verification
// cards, completion reminders, IDE completion pushes, text replies) and
// laid out per platform: internal/card/lark (card JSON 2.0, buttons) and
// internal/card/dingtalk (StandardCard markdown, long-press reply hints).
// Every text is screened for credentials (internal/redact) before it is
// stored or sent; long replies are paged.
//
// Delivery: each card has a wanted and a sent revision (card.desired_rev,
// card.sent_rev) and its view in card.content, so a restart resumes
// undelivered cards with the same idempotency key (Lark uuid, DingTalk
// cardBizId) and never runs a task or asks for an approval again. Updates
// of one card are serial; a progress update waits at least a second after
// the previous send, a terminal update does not and replaces the progress
// update still waiting; a Lark message gets at most 5 sends a second, and
// a Lark card older than 14 days gets a text reply instead of the update.
// Messages go out through im.Outbound; the platform transports are tasks
// 16 and 17.
package card

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"time"

	"agentrelay/internal/im"
	"agentrelay/internal/redact"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Files sends back the files the AI named in 【图片】 and 【文件】 lines of
// a final reply (task 13). Send is called once per round, in its own
// goroutine, after the round's task card is on the platform (job.ReplyTo
// is its message): it checks the files (design「附件」发), sends the
// accepted ones as replies under the card and returns the refused ones,
// which the card then lists as 没有发送.
type Files interface {
	Send(ctx context.Context, job FileJob) ([]Unsent, error)
}

// FileJob is a round's files to send back.
type FileJob struct {
	Chat    scheduler.Chat
	TaskID  int64
	Number  int64
	RoundID int64
	ReplyTo string // the task card's platform message
	Files   []OutFile
}

// Config wires a Notifier. DB, Store and Outbound are required.
type Config struct {
	// DB is the database store.Open opened; the Notifier keeps the card
	// table's delivery columns (desired_rev, sent_rev, delivery_state,
	// content).
	DB *sql.DB
	// Store registers the cards the Notifier adds (pages, reminders,
	// verification cards, IDE pushes) and records platform IDs
	// (SetCardPlatformID) for quoted replies.
	Store *task.Store
	// Outbound returns a channel's sender, nil while the channel is not
	// connected (the delivery waits and retries).
	Outbound func(im.ID) im.Outbound
	// Secrets returns the raw values to hide in everything sent: the apps'
	// secrets AgentRelay keeps in the secret file. It is called often and must
	// be cheap (keep the values in memory). Nil hides none by value.
	Secrets func() []string
	// Files sends back the AI's files (task 13). Nil lists them all as not
	// sent.
	Files Files
	// Clock paces deliveries; nil is the system clock.
	Clock Clock
	// Location is the time zone of the times on cards; nil is time.Local.
	Location *time.Location
	// SessionTitle is the title of an executor's session (a task's session:
	// imported by /use or 在手机上接着做, or begun by a message), shown on the
	// task's cards as their conversation the way Kiro IDE lists it; nil or
	// "" shows the start of the task's first message instead.
	SessionTitle func(ctx context.Context, exec task.Executor, session string) string
	// ModelName is the name of a custom model by its internal ID, read
	// when a card is drawn, so a rename shows on the next card (第 6 版).
	// Nil or "" shows 「已删除的 AI 助手」.
	ModelName func(id string) string
	// Logf gets diagnostics: card IDs and codes, never content.
	Logf func(format string, args ...any)
}

// Notifier is safe for concurrent use. New, then Run in the background;
// Notify may be called before Run starts (the intents wait).
type Notifier struct {
	cfg   Config
	db    *sql.DB
	store *task.Store
	clock Clock
	loc   *time.Location

	mu       sync.Mutex
	queue    []item
	idle     bool
	next     time.Time
	inflight int
	running  bool
	wake     chan struct{}
	results  chan result
	done     chan struct{}
	wg       sync.WaitGroup

	// Owned by the Run goroutine.
	slots   map[int64]*slot
	byRound map[int64]int64
	windows map[string]*window
	texts   []*textJob
}

// New checks cfg and returns a Notifier.
func New(cfg Config) (*Notifier, error) {
	if cfg.DB == nil || cfg.Store == nil || cfg.Outbound == nil {
		return nil, errors.New("card: DB, Store and Outbound are required")
	}
	if cfg.Clock == nil {
		cfg.Clock = systemClock{}
	}
	if cfg.Location == nil {
		cfg.Location = time.Local
	}
	return &Notifier{cfg: cfg, db: cfg.DB, store: cfg.Store, clock: cfg.Clock, loc: cfg.Location,
		wake: make(chan struct{}, 1), results: make(chan result), done: make(chan struct{}),
		slots: map[int64]*slot{}, byRound: map[int64]int64{}, windows: map[string]*window{}}, nil
}

// item is an intent, or a function run by the Run goroutine in order with
// the intents.
type item struct {
	intent scheduler.Intent
	fn     func(ctx context.Context)
}

// Notify takes an intent of the scheduler and returns at once.
func (n *Notifier) Notify(_ context.Context, in scheduler.Intent) {
	n.push(item{intent: in})
}

func (n *Notifier) push(it item) {
	n.mu.Lock()
	n.queue = append(n.queue, it)
	n.idle = false
	n.mu.Unlock()
	select {
	case n.wake <- struct{}{}:
	default:
	}
}

// do runs fn in the Run goroutine after the intents notified so far and
// waits for it, or for ctx.
func (n *Notifier) do(ctx context.Context, fn func(ctx context.Context)) error {
	finished := make(chan struct{})
	n.push(item{fn: func(c context.Context) {
		defer close(finished)
		fn(c)
	}})
	select {
	case <-finished:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Retry makes the cards and replies that are waiting after a failed
// attempt try again now, for example after a channel reconnected (R7.4).
func (n *Notifier) Retry() {
	n.push(item{fn: func(ctx context.Context) {
		for _, s := range n.slots {
			if s.sent < s.desired && (s.state == StateRetrying || s.state == StateFailed) {
				s.failures, s.retryAt, s.failSince, s.state = 0, time.Time{}, time.Time{}, StatePending
			}
		}
		for _, j := range n.texts {
			j.failures, j.retryAt = 0, time.Time{}
		}
		n.resume(ctx)
	}})
}

// Latest returns what the card with this platform message ID shows now
// (its wanted revision), after the intents notified so far. The Lark
// adapter answers a button callback with it (lark.CallbackResponse), so
// the tapped card turns grey at once.
func (n *Notifier) Latest(ctx context.Context, platformID string) (im.Card, error) {
	var out im.Card
	var lerr error
	err := n.do(ctx, func(dctx context.Context) {
		id, err := cardByPlatform(dctx, n.db, platformID)
		if err != nil {
			lerr = err
			return
		}
		s, err := n.slotFor(dctx, id, nil)
		if err != nil {
			lerr = err
			return
		}
		out = s.card
		if s.desired == 0 {
			out = n.render(s)
		}
	})
	if err != nil {
		return im.Card{}, err
	}
	return out, lerr
}

// Delivery is where a card is.
type Delivery struct {
	CardID     int64
	PlatformID string
}

// VerifyCard is a state of the verification card of 「试一下」(R4.1), for
// the channel providers (tasks 16, 17).
type VerifyCard struct {
	Chat     scheduler.Chat
	CardID   int64     // 0 the first time: the card is registered (kind verify)
	VerifyID string    // the Lark button's verify_id
	State    string    // VerifyReceived, VerifyUpdated or VerifyDone
	At       time.Time // when the owner's message arrived
	// Contact draws the first message's card instead (Lark, the setup
	// page's 「发消息试试」): received asks 「是你本人吗？」 with the button
	// 「是我，开始干活」, updated says the phone confirmed and the Mac has
	// to confirm too, done shows 「✓ 是我」.
	Contact bool
}

// Verify shows the verification card in state v.State (sent the first
// time, updated in place afterwards) and waits until the platform has it,
// so the setup page can show each step's result. The error is the
// delivery's when it failed or ctx ended first; it wraps the last
// attempt's error (the platform's refusal) when there was one.
//
// A call is the owner's request now: a card waiting to try again after a
// failure, or given up, tries again at once (the page's 「重试」).
func (n *Notifier) Verify(ctx context.Context, v VerifyCard) (Delivery, error) {
	ch := make(chan waitResult, 1)
	var out Delivery
	var sl *slot
	err := n.do(ctx, func(dctx context.Context) {
		s, err := n.slotFor(dctx, v.CardID, func() (int64, error) {
			return n.store.RegisterCard(dctx, task.CardInput{Kind: task.CardVerify, Channel: string(v.Chat.Channel), ChatID: v.Chat.ChatID})
		})
		if err != nil {
			ch <- waitResult{err: err}
			return
		}
		e := s.env
		if e.Verify == nil {
			e.Verify = &verifyView{VerifyID: n.screen(v.VerifyID), AtMs: ms(v.At), Contact: v.Contact}
		}
		e.Verify.State = v.State
		if v.State == VerifyDone && e.Verify.DoneAtMs == 0 {
			e.Verify.DoneAtMs = ms(n.clock.Now())
		}
		n.want(dctx, s, false, false)
		if s.sent < s.desired && (s.state == StateRetrying || s.state == StateFailed) {
			s.failures, s.retryAt, s.failSince, s.state = 0, time.Time{}, time.Time{}, StatePending
		}
		sl = s
		out.CardID = s.id
		s.waiters = append(s.waiters, waiter{rev: s.desired, ch: ch})
		n.settle(s, true)
	})
	if err != nil {
		return out, err
	}
	select {
	case r := <-ch:
		out.PlatformID = r.platform
		return out, r.err
	case <-ctx.Done():
	}
	// Still trying: say why the attempts so far failed.
	var last error
	qctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if n.do(qctx, func(context.Context) { last = sl.lastErr }) == nil && last != nil {
		return out, fmt.Errorf("%w; last attempt: %w", ctx.Err(), last)
	}
	return out, ctx.Err()
}

// Text sends a text message the scheduler does not know of: the welcome
// text (Welcome, tasks 16 and 17) and the status notifications of task 19
// (已上线, missing dependencies, the daily status). Like every reply it
// is screened, paged and retried for a while; replyTo may be empty. It
// returns at once.
func (n *Notifier) Text(chat scheduler.Chat, replyTo, text string) {
	n.push(item{fn: func(context.Context) {
		n.queueText(chat, replyTo, text)
	}})
}

// IDENotice is an IDE completion push (R9.3), for task 18.
type IDENotice struct {
	Chat       scheduler.Chat
	CardID     int64  // the first page's card when the caller registered it; 0: registered here
	Session    string // the IDE session (card.ide_session_id)
	Group      bool   // to a group chat: no 在这个会话里继续
	Workspace  string // the workspace's name, for the footer
	Title      string // the session's title
	Conclusion string // the last assistant reply
	Model      string // the session's model, for the footer; "" shows -
	// Host, the context usage, the account's credits and the time, for
	// the footer (scheduler.IDENotice).
	Host         string
	ContextPct   float64
	ContextKnown bool
	Quota        string
	At           time.Time
}

// IDENotice sends 「IDE 做完了｜<标题>」 with the conclusion as cards, paged and
// screened like a final reply. Every page is a card of kind ide_notice
// with the session, so a long-press reply on any of them finds the
// session. It returns the first page's card ID (for ide_notice.card_id);
// delivery goes on in the background.
func (n *Notifier) IDENotice(ctx context.Context, in IDENotice) (int64, error) {
	var first int64
	var ferr error
	err := n.do(ctx, func(dctx context.Context) { first, ferr = n.applyNotice(dctx, in) })
	if err != nil {
		return 0, err
	}
	return first, ferr
}

func (n *Notifier) screen(s string) string {
	if n.cfg.Secrets == nil {
		return redact.Screen(s)
	}
	return redact.Screen(s, n.cfg.Secrets()...)
}

func (n *Notifier) logf(format string, args ...any) {
	if n.cfg.Logf != nil {
		n.cfg.Logf(format, args...)
	}
}

// pen draws for chatID on channel ch. DingTalk cards have buttons when
// the adapter says the chat's line can show them (im.ButtonCards: a card
// template); otherwise the body carries the long-press reply hints.
func (n *Notifier) pen(ch im.ID, chatID string) pen {
	d := dialectOf(ch)
	if ch == DingTalk && n.cfg.Outbound != nil {
		if b, ok := n.cfg.Outbound(ch).(im.ButtonCards); ok && b.CardButtons(chatID) {
			d.buttons = true
		}
	}
	return pen{d: d, loc: n.loc, name: n.cfg.ModelName}
}

// newKey is a random UUID (version 4): a card's Lark uuid or DingTalk
// cardBizId.
func newKey() string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	b[6] = b[6]&0x0f | 0x40
	b[8] = b[8]&0x3f | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:])
}
