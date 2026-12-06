package control

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"syscall"
	"time"
)

// ErrNotRunning means nothing answers at the socket: there is no socket
// file, or nobody listens on it.
var ErrNotRunning = errors.New("control: the background is not running")

// ReplyError is a reply with OK false.
type ReplyError struct {
	Code    string
	Message string
}

func (e *ReplyError) Error() string {
	if e.Message == "" {
		return "control: " + e.Code
	}
	return "control: " + e.Code + ": " + e.Message
}

// maxReply bounds a reply line.
const maxReply = 4 << 20

// Call sends req to the socket at path and returns the reply. Without a
// deadline on ctx it gives up after 10 seconds (gui-next: its wait plus 10
// seconds). A reply with OK false comes back with a *ReplyError.
func Call(ctx context.Context, path string, req Request) (Reply, error) {
	if _, ok := ctx.Deadline(); !ok {
		timeout := requestTimeout
		if req.Op == OpGUINext {
			timeout += time.Duration(req.WaitMS) * time.Millisecond
		}
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, timeout)
		defer cancel()
	}
	var d net.Dialer
	conn, err := d.DialContext(ctx, "unix", path)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return Reply{}, ErrNotRunning
		}
		return Reply{}, fmt.Errorf("control: connect: %w", err)
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.SetDeadline(time.Now()) })
	defer stop()
	b, err := json.Marshal(req)
	if err != nil {
		return Reply{}, fmt.Errorf("control: request: %w", err)
	}
	// A refused peer gets its reply before the server reads anything, so a
	// failed write still leaves a reply to read.
	_, _ = conn.Write(append(b, '\n'))
	line, err := readLine(bufio.NewReader(conn), maxReply)
	if err != nil {
		if ctx.Err() != nil {
			return Reply{}, fmt.Errorf("control: no reply: %w", ctx.Err())
		}
		return Reply{}, fmt.Errorf("control: no reply: %w", err)
	}
	var r Reply
	if err := json.Unmarshal(line, &r); err != nil {
		return Reply{}, fmt.Errorf("control: bad reply: %w", err)
	}
	if !r.OK {
		return r, &ReplyError{Code: r.Error, Message: r.Message}
	}
	return r, nil
}

// IsRefused reports whether err is the server refusing the calling process.
func IsRefused(err error) bool {
	var re *ReplyError
	return errors.As(err, &re) && re.Code == CodeRefused
}
