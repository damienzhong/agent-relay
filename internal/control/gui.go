package control

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"
)

// ErrClosed is returned once the queue is closed (the background stops).
var ErrClosed = errors.New("control: GUI queue closed")

// ErrUnknownRequest is returned by Complete for an ID that is not
// outstanding: already answered, given up on, or from another run of the
// background.
var ErrUnknownRequest = errors.New("control: unknown GUI request")

// GUIError is a GUI request that failed: Code is a GUI… error code.
type GUIError struct {
	Code    string
	Message string
}

func (e *GUIError) Error() string {
	if e.Message == "" {
		return "control: GUI request failed: " + e.Code
	}
	return "control: GUI request failed: " + e.Code + ": " + e.Message
}

const (
	// guiAlive is how long after its last poll a GUI process counts as
	// running: it polls again as soon as a gui-next returns.
	guiAlive = MaxGUIWait + 10*time.Second
	// relaunchGap spaces out attempts to start the GUI process.
	relaunchGap = 10 * time.Second
)

// GUIQueue carries operations that need a GUI session from the background
// to the GUI process, which takes them with gui-next and answers with
// gui-result.
type GUIQueue struct {
	launch func() error
	prefix string // per queue, so answers meant for an earlier run never match

	mu         sync.Mutex
	n          int64
	waiting    []*guiCall          // submitted, not yet taken
	calls      map[string]*guiCall // outstanding, taken or not
	wake       chan struct{}       // closed when a request is added or the queue closes
	pollers    int
	lastPoll   time.Time
	lastLaunch time.Time
	closed     bool
}

type guiCall struct {
	req  GUIRequest
	done chan guiOutcome // buffered; written once
}

type guiOutcome struct {
	result json.RawMessage
	err    error
}

// NewGUIQueue returns a queue. launch starts the GUI process (open -a the
// app); Submit calls it when no GUI process has polled lately. A nil launch
// never starts one.
func NewGUIQueue(launch func() error) *GUIQueue {
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	return &GUIQueue{launch: launch, prefix: hex.EncodeToString(b), calls: map[string]*guiCall{}, wake: make(chan struct{})}
}

// Submit asks the GUI process to do kind with params (marshalled to JSON,
// nil for none) and waits for the result. ctx bounds the wait, which
// includes the user's time in a panel. A failed request returns *GUIError.
func (q *GUIQueue) Submit(ctx context.Context, kind string, params any) (json.RawMessage, error) {
	var p json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return nil, fmt.Errorf("control: GUI params: %w", err)
		}
		p = b
	}
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return nil, ErrClosed
	}
	q.n++
	c := &guiCall{req: GUIRequest{ID: fmt.Sprintf("%s-%d", q.prefix, q.n), Kind: kind, Params: p}, done: make(chan guiOutcome, 1)}
	q.waiting = append(q.waiting, c)
	q.calls[c.req.ID] = c
	q.signal()
	now := time.Now()
	launch := q.launch != nil && q.pollers == 0 && now.Sub(q.lastPoll) > guiAlive && now.Sub(q.lastLaunch) > relaunchGap
	if launch {
		q.lastLaunch = now
	}
	q.mu.Unlock()

	if launch {
		if err := q.launch(); err != nil {
			q.forget(c.req.ID)
			return nil, &GUIError{Code: GUIUnavailable, Message: err.Error()}
		}
	}
	select {
	case out := <-c.done:
		return out.result, out.err
	case <-ctx.Done():
		q.forget(c.req.ID)
		return nil, ctx.Err()
	}
}

// Pollers is the number of GUI processes waiting in Next.
func (q *GUIQueue) Pollers() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return q.pollers
}

// signal wakes the pollers; q.mu is held.
func (q *GUIQueue) signal() {
	close(q.wake)
	q.wake = make(chan struct{})
}

func (q *GUIQueue) forget(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	delete(q.calls, id)
	q.dropWaiting(id)
}

// dropWaiting removes id from the waiting list; q.mu is held.
func (q *GUIQueue) dropWaiting(id string) {
	for i, c := range q.waiting {
		if c.req.ID == id {
			q.waiting = append(q.waiting[:i], q.waiting[i+1:]...)
			return
		}
	}
}

// Next takes the oldest waiting request, waiting until ctx is done for one
// to arrive; it returns nil when none did.
func (q *GUIQueue) Next(ctx context.Context) (*GUIRequest, error) {
	q.mu.Lock()
	q.pollers++
	q.lastPoll = time.Now()
	defer func() {
		q.mu.Lock()
		q.pollers--
		q.lastPoll = time.Now()
		q.mu.Unlock()
	}()
	for {
		if q.closed {
			q.mu.Unlock()
			return nil, ErrClosed
		}
		if len(q.waiting) > 0 {
			c := q.waiting[0]
			q.waiting = q.waiting[1:]
			q.mu.Unlock()
			r := c.req
			return &r, nil
		}
		wake := q.wake
		q.mu.Unlock()
		select {
		case <-wake:
			q.mu.Lock()
		case <-ctx.Done():
			return nil, nil
		}
	}
}

// Return puts a request taken by Next back at the front, when it could not
// be handed to the GUI process.
func (q *GUIQueue) Return(id string) {
	q.mu.Lock()
	defer q.mu.Unlock()
	c, ok := q.calls[id]
	if !ok || q.closed {
		return
	}
	q.dropWaiting(id)
	q.waiting = append([]*guiCall{c}, q.waiting...)
	q.signal()
}

// Complete answers request id: with result, or with the error code when
// code is not empty.
func (q *GUIQueue) Complete(id string, result json.RawMessage, code, message string) error {
	q.mu.Lock()
	c, ok := q.calls[id]
	if ok {
		delete(q.calls, id)
		q.dropWaiting(id)
	}
	q.mu.Unlock()
	if !ok {
		return ErrUnknownRequest
	}
	if code != "" {
		c.done <- guiOutcome{err: &GUIError{Code: code, Message: message}}
	} else {
		c.done <- guiOutcome{result: result}
	}
	return nil
}

// Close fails the outstanding and later requests with ErrClosed and
// releases the pollers.
func (q *GUIQueue) Close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	q.closed = true
	for id, c := range q.calls {
		c.done <- guiOutcome{err: ErrClosed}
		delete(q.calls, id)
	}
	q.waiting = nil
	q.signal()
}
