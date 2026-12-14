package wt

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"sync"
	"sync/atomic"
)

// cdp is a connection to Chrome's DevTools endpoint (the browser target)
// over --remote-debugging-pipe: Chrome reads commands from its fd 3 and
// writes replies and events to its fd 4, each message ending in a NUL
// byte. There is no DevTools port, so no other process on the Mac (a
// task's script, say) can reach the dedicated Chrome and its cookies.
type cdp struct {
	w      io.WriteCloser
	r      io.ReadCloser
	wmu    sync.Mutex
	nextID atomic.Int64

	mu      sync.Mutex
	pending map[int64]chan cdpMsg
	waiters map[string][]chan json.RawMessage // sessionID + " " + method
	closed  chan struct{}
	err     error
}

type cdpMsg struct {
	ID        int64           `json:"id,omitempty"`
	Method    string          `json:"method,omitempty"`
	Params    json.RawMessage `json:"params,omitempty"`
	Result    json.RawMessage `json:"result,omitempty"`
	SessionID string          `json:"sessionId,omitempty"`
	Error     *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

// maxMessage bounds one message from Chrome (screenshots are large).
const maxMessage = 64 << 20

// pipeCDP talks to Chrome over w (its fd 3) and r (its fd 4).
func pipeCDP(w io.WriteCloser, r io.ReadCloser) *cdp {
	c := &cdp{w: w, r: r, pending: map[int64]chan cdpMsg{}, waiters: map[string][]chan json.RawMessage{}, closed: make(chan struct{})}
	go c.read()
	return c
}

func (c *cdp) read() {
	br := bufio.NewReaderSize(c.r, 1<<20)
	fail := func(err error) {
		c.mu.Lock()
		c.err = err
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.mu.Unlock()
		close(c.closed)
	}
	var buf []byte
	for {
		chunk, err := br.ReadSlice(0)
		if errors.Is(err, bufio.ErrBufferFull) {
			buf = append(buf, chunk...)
			if len(buf) > maxMessage {
				fail(errors.New("wt: a DevTools message is too large"))
				return
			}
			continue
		}
		if err != nil {
			fail(err)
			return
		}
		buf = append(buf, chunk[:len(chunk)-1]...)
		var m cdpMsg
		jerr := json.Unmarshal(buf, &m)
		buf = buf[:0]
		if jerr != nil {
			continue
		}
		c.mu.Lock()
		if m.ID != 0 {
			if ch, ok := c.pending[m.ID]; ok {
				ch <- m
				delete(c.pending, m.ID)
			}
		} else if m.Method != "" {
			key := m.SessionID + " " + m.Method
			for _, ch := range c.waiters[key] {
				select {
				case ch <- m.Params:
				default:
				}
			}
		}
		c.mu.Unlock()
	}
}

// call sends method to session ("" is the browser) and decodes the result
// into out (nil: ignore it).
func (c *cdp) call(ctx context.Context, session, method string, params, out any) error {
	id := c.nextID.Add(1)
	ch := make(chan cdpMsg, 1)
	c.mu.Lock()
	if c.err != nil {
		c.mu.Unlock()
		return fmt.Errorf("wt: browser connection: %w", c.err)
	}
	c.pending[id] = ch
	c.mu.Unlock()
	msg := map[string]any{"id": id, "method": method}
	if params != nil {
		msg["params"] = params
	}
	if session != "" {
		msg["sessionId"] = session
	}
	b, err := json.Marshal(msg)
	if err == nil {
		c.wmu.Lock()
		_, err = c.w.Write(append(b, 0))
		c.wmu.Unlock()
	}
	if err != nil {
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return err
	}
	select {
	case m, ok := <-ch:
		if !ok {
			return errors.New("wt: the browser closed the connection")
		}
		if m.Error != nil {
			return fmt.Errorf("wt: %s: %s", method, m.Error.Message)
		}
		if out != nil && len(m.Result) > 0 {
			return json.Unmarshal(m.Result, out)
		}
		return nil
	case <-ctx.Done():
		c.mu.Lock()
		delete(c.pending, id)
		c.mu.Unlock()
		return ctx.Err()
	}
}

// listen returns a channel that gets the params of session's method
// events until stop is called.
func (c *cdp) listen(session, method string) (<-chan json.RawMessage, func()) {
	ch := make(chan json.RawMessage, 8)
	key := session + " " + method
	c.mu.Lock()
	c.waiters[key] = append(c.waiters[key], ch)
	c.mu.Unlock()
	return ch, func() {
		c.mu.Lock()
		defer c.mu.Unlock()
		list := c.waiters[key]
		for i, x := range list {
			if x == ch {
				c.waiters[key] = append(list[:i], list[i+1:]...)
				break
			}
		}
		if len(c.waiters[key]) == 0 {
			delete(c.waiters, key)
		}
	}
}

func (c *cdp) close() {
	_ = c.w.Close()
	_ = c.r.Close()
}
