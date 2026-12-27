package app

import (
	"context"
	"database/sql"
	"errors"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/control"
	"agentrelay/internal/im"
)

// schedulerPart is the scheduler as app.Scheduler.
type schedulerPart struct{ sys *System }

func (p schedulerPart) Run(ctx context.Context) error {
	if p.sys.WT != nil {
		go p.sys.WT.Run(ctx) // the work sites' periodic login check
	}
	read := make(chan struct{})
	go func() { p.sys.Memory.Run(ctx); close(read) }()
	defer func() {
		if ctx.Err() != nil {
			<-read // a reading under way ends its process first
		}
	}()
	err := p.sys.Scheduler.Run(ctx)
	if errors.Is(err, context.Canceled) {
		return nil
	}
	return err
}

func (p schedulerPart) StopIntake() { p.sys.Scheduler.StopIntake() }

func (p schedulerPart) Shutdown(ctx context.Context) error { return p.sys.Scheduler.Shutdown(ctx) }

// Tasks lists the tasks with a round running, waiting for approval or
// queued, oldest activity first.
func (p schedulerPart) Tasks(ctx context.Context) ([]control.Task, error) {
	rows, err := p.sys.deps.DB.QueryContext(ctx, `SELECT t.number, t.channel, w.name,
		COALESCE((SELECT state FROM round WHERE task_id = t.id AND state IN ('accepted', 'running', 'waiting_approval')), 'queued'),
		COALESCE((SELECT COALESCE(started_at, created_at) FROM round WHERE task_id = t.id AND state IN ('accepted', 'running', 'waiting_approval')),
			(SELECT MIN(created_at) FROM round WHERE task_id = t.id AND state = 'queued')),
		(SELECT COUNT(*) FROM round WHERE task_id = t.id AND state = 'queued')
		FROM task t JOIN workspace w ON w.id = t.workspace_id
		WHERE EXISTS (SELECT 1 FROM round r WHERE r.task_id = t.id AND r.state IN ('queued', 'accepted', 'running', 'waiting_approval'))
		ORDER BY t.number`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []control.Task
	for rows.Next() {
		var t control.Task
		var since sql.NullInt64
		var queued int
		if err := rows.Scan(&t.Number, &t.Channel, &t.Workspace, &t.State, &since, &queued); err != nil {
			return nil, err
		}
		if t.State == "accepted" {
			t.State = "running"
		}
		if t.State != "queued" {
			t.Queued = queued
		} else if queued > 1 {
			t.Queued = queued - 1
		}
		if since.Valid {
			t.Since = time.UnixMilli(since.Int64)
		}
		out = append(out, t)
	}
	return out, rows.Err()
}

// DevChat is the simulated channel's address, empty without --dev.
func (p schedulerPart) DevChat() string {
	if p.sys.Dev == nil {
		return ""
	}
	return p.sys.Dev.URL()
}

// Intake is the intake switch for status: open or paused, empty when it
// cannot be read.
func (p schedulerPart) Intake(ctx context.Context) string {
	var state string
	if err := p.sys.DB.QueryRowContext(ctx, `SELECT state FROM intake_state WHERE id=1`).Scan(&state); err != nil {
		return ""
	}
	return state
}

// channelsPart runs the card renderer and every channel's Receive. On
// stop (after the scheduler's Shutdown) it lets the renderer deliver what
// is queued for a moment, then stops it and the channels.
type channelsPart struct {
	sys  *System
	once sync.Once
}

// drainFor bounds the last deliveries at stop; app.Run waits closeTimeout
// (5 s) for all components.
const drainFor = 3 * time.Second

func (p *channelsPart) Run(ctx context.Context) error {
	sys := p.sys
	nctx, stopCards := context.WithCancel(context.Background())
	rctx, stopReceive := context.WithCancel(context.Background())
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if err := sys.Notifier.Run(nctx); err != nil && !errors.Is(err, context.Canceled) {
			sys.logf("app: cards: %v", err)
		}
	}()
	if sys.Dev != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := sys.Dev.Run(rctx); err != nil {
				sys.logf("app: devchat: %v", err)
			}
		}()
	}
	handle := func(ev im.Event) {
		if err := sys.Scheduler.Handle(rctx, ev); err != nil {
			sys.logf("app: event %s: %v", ev.Kind, err)
		}
	}
	for _, ch := range sys.Channels {
		ch := ch
		wg.Add(1)
		go func() {
			defer wg.Done()
			if err := ch.Adapter.Receive(rctx, handle); err != nil && !errors.Is(err, context.Canceled) {
				sys.logf("app: channel %s: %v", ch.Adapter.ID(), err)
			}
		}()
	}
	<-ctx.Done()
	dctx, cancel := context.WithTimeout(context.Background(), drainFor)
	if err := sys.Notifier.Drain(dctx); err != nil {
		sys.logf("app: cards still undelivered at stop; the next start resumes them")
	}
	cancel()
	stopReceive()
	stopCards()
	wg.Wait()
	p.once.Do(sys.close)
	return nil
}

// Lines lists the effective lines with their connection and login.
func (p *channelsPart) Lines(ctx context.Context) ([]control.Line, error) {
	rows, err := p.sys.deps.DB.QueryContext(ctx, `SELECT b.channel, b.app_id, e.executor, s.line_state, COALESCE(s.pause_reason, ''), e.login_state
		FROM setup_profile s JOIN binding b ON b.id = s.binding_id JOIN executor_profile e ON e.id = s.executor_profile_id
		WHERE s.effective = 1 ORDER BY b.channel, s.id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []control.Line
	for rows.Next() {
		var l control.Line
		var app, login string
		if err := rows.Scan(&l.Channel, &app, &l.Executor, &l.State, &l.PauseReason, &login); err != nil {
			return nil, err
		}
		for _, ch := range p.sys.Channels {
			if string(ch.Adapter.ID()) == l.Channel && ch.Connection != nil {
				state, code := ch.Connection(app)
				l.Connection = state
				if state != "online" {
					l.ConnectionCode = code
				}
			}
		}
		switch {
		case l.PauseReason == "login_expired" || login == "failed":
			l.Login = "expired"
		case login == "passed":
			l.Login = "ok"
		default:
			l.Login = "unknown"
		}
		out = append(out, l)
	}
	return out, rows.Err()
}

// setupPart is the setup page as app.Setup: the server listens from Build
// on; Run only waits for the stop.
type setupPart struct{ sys *System }

func (p setupPart) Run(ctx context.Context) error {
	<-ctx.Done()
	return nil
}

// Ticket issues a one-time ticket: the server's address is
// http://127.0.0.1:<port>/setup#<ticket>.
func (p setupPart) Ticket(context.Context) (control.Ticket, error) {
	raw, err := p.sys.Page.IssueTicket()
	if err != nil {
		return control.Ticket{}, err
	}
	u, err := url.Parse(raw)
	if err != nil {
		return control.Ticket{}, err
	}
	port, err := strconv.Atoi(u.Port())
	if err != nil {
		return control.Ticket{}, err
	}
	return control.Ticket{Port: port, Value: strings.TrimPrefix(u.Fragment, "#")}, nil
}
