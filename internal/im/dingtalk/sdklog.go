package dingtalk

import (
	"encoding/json"
	"sync"
	"time"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/logger"
)

// The SDK's logger is process-wide. It is installed once, before the first
// client of this package exists, and drops every line: debug lines carry
// raw frames (with sessionWebhook) and the endpoint request (with the
// Client Secret); this package logs states and codes itself.
//
// It also gives a frame's turn back (ackTurns): v0.9.1 handles every frame
// in its own goroutine and writes the frame's acknowledgement to the
// websocket from there without a lock, so two frames close together write
// at once (gorilla/websocket allows one writer). Each handler here takes
// its connection's turn before it returns; the SDK's debug line right
// after the acknowledgement's write ("[wire] [websocket] local =>
// remote", with the acknowledgement and its messageId) gives the turn
// back, or ackWait does.
var installLogger sync.Once

func quietSDK() { installLogger.Do(func() { logger.SetLogger(sdkLogger{}) }) }

// ackWireFormat is the SDK's debug line after an acknowledgement's write.
const ackWireFormat = "[wire] [websocket] local => remote:\n%s"

type sdkLogger struct{}

func (sdkLogger) Debugf(format string, args ...interface{}) {
	if format != ackWireFormat || len(args) != 1 {
		return
	}
	s, ok := args[0].(string)
	if !ok {
		return
	}
	var ack struct {
		Headers map[string]string `json:"headers"`
	}
	if json.Unmarshal([]byte(s), &ack) == nil {
		acks.written(ack.Headers["messageId"])
	}
}

func (sdkLogger) Infof(string, ...interface{})    {}
func (sdkLogger) Warningf(string, ...interface{}) {}
func (sdkLogger) Errorf(string, ...interface{})   {}
func (sdkLogger) Fatalf(string, ...interface{})   {} // the SDK does not call it

// ackWait is how long a frame keeps its connection's turn when the SDK's
// line never comes.
var ackWait = 2 * time.Second

// ackTurns maps the messageId of a frame whose acknowledgement is not
// written yet to the function that gives its turn back.
type ackTurns struct {
	mu      sync.Mutex
	pending map[string][]chan struct{}
}

var acks = &ackTurns{pending: map[string][]chan struct{}{}}

func (a *ackTurns) add(id string) chan struct{} {
	done := make(chan struct{})
	a.mu.Lock()
	a.pending[id] = append(a.pending[id], done)
	a.mu.Unlock()
	return done
}

func (a *ackTurns) written(id string) {
	a.mu.Lock()
	q := a.pending[id]
	var done chan struct{}
	if len(q) > 0 {
		done = q[0]
		if len(q) == 1 {
			delete(a.pending, id)
		} else {
			a.pending[id] = q[1:]
		}
	}
	a.mu.Unlock()
	if done != nil {
		close(done)
	}
}

func (a *ackTurns) forget(id string, done chan struct{}) {
	a.mu.Lock()
	defer a.mu.Unlock()
	q := a.pending[id]
	for i, d := range q {
		if d == done {
			q = append(q[:i:i], q[i+1:]...)
			break
		}
	}
	if len(q) == 0 {
		delete(a.pending, id)
	} else {
		a.pending[id] = q
	}
}

// take waits for the connection's turn for frame id and keeps it until the
// SDK has written the frame's acknowledgement (or ackWait passed).
func (cn *conn) take(id string) {
	cn.turn <- struct{}{}
	done := acks.add(id)
	wait := ackWait
	go func() {
		t := time.NewTimer(wait)
		select {
		case <-done:
			t.Stop()
		case <-t.C:
			acks.forget(id, done)
		}
		<-cn.turn
	}()
}

// closeClient closes an SDK client in the connection's turn, after the
// acknowledgements being written.
func (cn *conn) closeClient(cli interface{ Close() }) {
	cn.turn <- struct{}{}
	cli.Close()
	<-cn.turn
}
