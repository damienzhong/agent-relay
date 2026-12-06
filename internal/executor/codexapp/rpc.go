package codexapp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"sync"
	"time"
)

// MaxLine is the longest app-server line read. A longer notification is
// skipped; a longer request or response ends the run, because a request
// nobody answers would hold the turn forever.
const MaxLine = 8 << 20

var (
	errClosed   = errors.New("codexapp: app-server closed its output")
	errTimeout  = errors.New("codexapp: app-server did not answer in time")
	errOverlong = errors.New("codexapp: app-server sent a request or response longer than MaxLine")
)

// message is one JSON-RPC message. app-server leaves out "jsonrpc".
type message struct {
	ID     json.RawMessage `json:"id,omitempty"`
	Method string          `json:"method,omitempty"`
	Params json.RawMessage `json:"params,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *rpcError       `json:"error,omitempty"`
}

func (m message) isRequest() bool      { return m.Method != "" && len(m.ID) > 0 }
func (m message) isNotification() bool { return m.Method != "" && len(m.ID) == 0 }
func (m message) isResponse() bool     { return m.Method == "" && len(m.ID) > 0 }

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string { return fmt.Sprintf("app-server error %d: %s", e.Code, e.Message) }

// conn is the JSON-RPC connection to one app-server process over its stdin
// and stdout.
type conn struct {
	w   io.WriteCloser
	wmu sync.Mutex
	tap *tap // tests: every line in and out

	mu     sync.Mutex
	nextID int64
	calls  map[int64]chan message

	done chan struct{} // closed when stdout ends
	// fatal receives the first protocol error that ends the run.
	fatal     chan error
	fatalOnce sync.Once

	onRequest func(message)
	onNotify  func(message)
	onMessage func() // any well-formed message
	malformed int    // lines that were not JSON-RPC messages, read side only
	skipped   int    // overlong notifications, read side only
}

// tap records protocol lines for fixtures: "C> " for lines to app-server,
// "S> " for lines from it, "# " for comments.
type tap struct {
	mu sync.Mutex
	w  io.Writer
}

func (t *tap) printf(format string, args ...any) {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	fmt.Fprintf(t.w, format, args...)
}

func newConn(w io.WriteCloser, tap *tap) *conn {
	return &conn{w: w, tap: tap, calls: map[int64]chan message{}, done: make(chan struct{}), fatal: make(chan error, 1)}
}

func (c *conn) fail(err error) {
	c.fatalOnce.Do(func() { c.fatal <- err })
}

// read reads stdout until it ends and dispatches every message. Handlers
// run on this goroutine, in arrival order.
func (c *conn) read(r io.Reader) {
	defer close(c.done)
	br := bufio.NewReaderSize(r, 64<<10)
	for {
		line, prefix, err := readLine(br, MaxLine)
		if err != nil {
			return
		}
		if line == nil {
			c.tapLine("S> ", []byte(`{"overlong":true}`))
			if notificationPrefix(prefix) {
				c.skipped++
				continue
			}
			c.fail(errOverlong)
			continue
		}
		var m message
		if json.Unmarshal(line, &m) != nil || !(m.isRequest() || m.isNotification() || m.isResponse()) {
			c.malformed++
			c.tapLine("S> ", line)
			continue
		}
		c.tapLine("S> ", line)
		if c.onMessage != nil {
			c.onMessage()
		}
		switch {
		case m.isResponse():
			id, err := strconv.ParseInt(string(m.ID), 10, 64)
			if err != nil {
				continue
			}
			c.mu.Lock()
			ch := c.calls[id]
			delete(c.calls, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- m
			}
		case m.isRequest():
			if c.onRequest != nil {
				c.onRequest(m)
			}
		default:
			if c.onNotify != nil {
				c.onNotify(m)
			}
		}
	}
}

func (c *conn) tapLine(prefix string, line []byte) {
	c.tap.printf("%s%s\n", prefix, line)
}

// send writes one message as one line.
func (c *conn) send(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	c.tapLine("C> ", b)
	_, err = c.w.Write(append(b, '\n'))
	return err
}

// notify sends a client notification.
func (c *conn) notify(method string) error {
	return c.send(struct {
		Method string `json:"method"`
	}{method})
}

// reply answers a server request.
func (c *conn) reply(id json.RawMessage, result any) error {
	return c.send(struct {
		ID     json.RawMessage `json:"id"`
		Result any             `json:"result"`
	}{id, result})
}

// replyError answers a server request with a JSON-RPC error.
func (c *conn) replyError(id json.RawMessage, code int, msg string) error {
	return c.send(struct {
		ID    json.RawMessage `json:"id"`
		Error rpcError        `json:"error"`
	}{id, rpcError{code, msg}})
}

// call sends a request and waits for its response, ctx, the end of stdout
// or timeout, whichever comes first.
func (c *conn) call(ctx context.Context, method string, params any, timeout time.Duration) (json.RawMessage, error) {
	ch := make(chan message, 1)
	c.mu.Lock()
	c.nextID++
	id := c.nextID
	c.calls[id] = ch
	c.mu.Unlock()
	forget := func() {
		c.mu.Lock()
		delete(c.calls, id)
		c.mu.Unlock()
	}
	err := c.send(struct {
		ID     int64  `json:"id"`
		Method string `json:"method"`
		Params any    `json:"params"`
	}{id, method, params})
	if err != nil {
		forget()
		return nil, fmt.Errorf("codexapp: %s: %w", method, err)
	}
	t := time.NewTimer(timeout)
	defer t.Stop()
	select {
	case m := <-ch:
		if m.Error != nil {
			return nil, fmt.Errorf("codexapp: %s: %w", method, m.Error)
		}
		return m.Result, nil
	case <-c.done:
		forget()
		return nil, fmt.Errorf("codexapp: %s: %w", method, errClosed)
	case <-ctx.Done():
		forget()
		return nil, fmt.Errorf("codexapp: %s: %w", method, ctx.Err())
	case <-t.C:
		forget()
		return nil, fmt.Errorf("codexapp: %s: %w", method, errTimeout)
	}
}

// readLine returns the next line without its line ending. A line longer
// than max is consumed and returned as nil, with its first bytes in
// prefix.
func readLine(br *bufio.Reader, max int) (line, prefix []byte, err error) {
	var buf []byte
	tooLong := false
	for {
		chunk, err := br.ReadSlice('\n')
		if !tooLong {
			if len(buf)+len(chunk) > max {
				tooLong = true
				prefix = append(buf, chunk...)
				if len(prefix) > 4096 {
					prefix = prefix[:4096]
				}
				prefix = append([]byte(nil), prefix...)
				buf = nil
			} else {
				buf = append(buf, chunk...)
			}
		}
		if err == bufio.ErrBufferFull {
			continue
		}
		if err != nil && (tooLong || len(buf) == 0 || err != io.EOF) {
			if tooLong && err == io.EOF {
				return nil, prefix, nil
			}
			return nil, nil, err
		}
		if tooLong {
			return nil, prefix, nil
		}
		return bytes.TrimRight(buf, "\r\n"), nil, nil
	}
}

// notificationPrefix reports whether the start of a line is a
// notification: app-server writes "method" before "id" and "params", so a
// top-level "params" reached without an "id" means there is none.
func notificationPrefix(prefix []byte) bool {
	dec := json.NewDecoder(bytes.NewReader(prefix))
	if t, err := dec.Token(); err != nil || t != json.Delim('{') {
		return false
	}
	method := false
	for {
		t, err := dec.Token()
		if err != nil {
			return false
		}
		key, ok := t.(string)
		if !ok {
			return false
		}
		switch key {
		case "id", "result", "error":
			return false
		case "params":
			return method
		case "method":
			var name string
			if dec.Decode(&name) != nil || name == "" {
				return false
			}
			method = true
		default:
			var skip json.RawMessage
			if dec.Decode(&skip) != nil {
				return false
			}
		}
	}
}
