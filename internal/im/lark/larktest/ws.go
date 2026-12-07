package larktest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	larkws "github.com/larksuite/oapi-sdk-go/v3/ws"
)

// wsReg counts connections per app.
type wsReg struct {
	connects map[string]int
}

// wsConn is one client connection.
type wsConn struct {
	app     string
	sock    *websocket.Conn
	wmu     sync.Mutex
	mu      sync.Mutex
	waiting map[string]chan larkws.Response
	closed  chan struct{}
	once    sync.Once
}

func (c *wsConn) close() {
	c.once.Do(func() {
		close(c.closed)
		_ = c.sock.Close()
	})
}

func (s *Server) endpoint(w http.ResponseWriter, r *http.Request) {
	var in larkws.BootstrapRequest
	_ = json.NewDecoder(r.Body).Decode(&in)
	s.mu.Lock()
	sec, ok := s.Apps[in.AppID]
	code := s.EndpointCode
	s.mu.Unlock()
	switch {
	case code != 0:
		writeJSON(w, http.StatusOK, map[string]any{"code": code, "msg": "synthetic endpoint refusal"})
	case !ok || sec != in.AppSecret:
		writeJSON(w, http.StatusOK, map[string]any{"code": larkws.AuthFailed, "msg": "app secret invalid"})
	default:
		u := "ws" + strings.TrimPrefix(s.URL, "http") + "/ws?device_id=dev-" + in.AppID + "&service_id=7&app=" + in.AppID
		writeJSON(w, http.StatusOK, map[string]any{"code": 0, "msg": "ok", "data": map[string]any{
			"URL": u, "ClientConfig": map[string]any{"ReconnectCount": -1, "ReconnectInterval": 1, "ReconnectNonce": 0, "PingInterval": 120}}})
	}
}

func (s *Server) accept(w http.ResponseWriter, r *http.Request) {
	app := r.URL.Query().Get("app")
	sock, err := upgrader.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &wsConn{app: app, sock: sock, waiting: map[string]chan larkws.Response{}, closed: make(chan struct{})}
	s.mu.Lock()
	if old := s.ws[app]; old != nil {
		old.close()
	}
	s.ws[app] = c
	if s.reg.connects == nil {
		s.reg.connects = map[string]int{}
	}
	s.reg.connects[app]++
	s.up.Broadcast()
	s.mu.Unlock()
	go s.read(c)
}

// read takes the client's frames: pings get a pong, data frames are
// responses to pushed events.
func (s *Server) read(c *wsConn) {
	defer func() {
		c.close()
		s.mu.Lock()
		if s.ws[c.app] == c {
			delete(s.ws, c.app)
		}
		s.up.Broadcast()
		s.mu.Unlock()
	}()
	for {
		_, data, err := c.sock.ReadMessage()
		if err != nil {
			return
		}
		var f larkws.Frame
		if f.Unmarshal(data) != nil {
			continue
		}
		hs := larkws.Headers(f.Headers)
		switch larkws.FrameType(f.Method) {
		case larkws.FrameTypeControl:
			if hs.GetString(larkws.HeaderType) == string(larkws.MessageTypePing) {
				pong := larkws.Frame{Method: int32(larkws.FrameTypeControl), Service: f.Service,
					Headers: []larkws.Header{{Key: larkws.HeaderType, Value: string(larkws.MessageTypePong)}}}
				if b, err := pong.Marshal(); err == nil {
					c.wmu.Lock()
					_ = c.sock.WriteMessage(websocket.BinaryMessage, b)
					c.wmu.Unlock()
				}
			}
		case larkws.FrameTypeData:
			var resp larkws.Response
			_ = json.Unmarshal(f.Payload, &resp)
			id := hs.GetString(larkws.HeaderMessageID)
			c.mu.Lock()
			ch := c.waiting[id]
			delete(c.waiting, id)
			c.mu.Unlock()
			if ch != nil {
				ch <- resp
			}
		}
	}
}

// WaitOnline waits until app's client is connected.
func (s *Server) WaitOnline(app string) error {
	deadline := time.Now().Add(wait)
	timer := time.AfterFunc(wait, func() {
		s.mu.Lock()
		s.up.Broadcast()
		s.mu.Unlock()
	})
	defer timer.Stop()
	s.mu.Lock()
	defer s.mu.Unlock()
	for s.ws[app] == nil {
		if time.Now().After(deadline) {
			return errors.New("larktest: the client did not connect")
		}
		s.up.Wait()
	}
	return nil
}

// Connects is how many times app's client connected.
func (s *Server) Connects(app string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reg.connects[app]
}

// Drop closes app's connection, as a network drop does.
func (s *Server) Drop(app string) {
	s.mu.Lock()
	c := s.ws[app]
	s.mu.Unlock()
	if c != nil {
		c.close()
	}
}

var pushSeq struct {
	sync.Mutex
	n int
}

// Push sends an event (the JSON of a v2 event or callback) to app's client
// as the platform does and returns the client's response: its code and,
// for a callback, the data it answered with.
func (s *Server) Push(app string, payload []byte) (code int, data []byte, err error) {
	s.mu.Lock()
	c := s.ws[app]
	s.mu.Unlock()
	if c == nil {
		return 0, nil, errors.New("larktest: no client connected")
	}
	pushSeq.Lock()
	pushSeq.n++
	id := "msg-" + strconv.Itoa(pushSeq.n)
	pushSeq.Unlock()
	f := larkws.Frame{SeqID: uint64(pushSeq.n), Method: int32(larkws.FrameTypeData), Service: 7, Headers: []larkws.Header{
		{Key: larkws.HeaderType, Value: string(larkws.MessageTypeEvent)},
		{Key: larkws.HeaderMessageID, Value: id},
		{Key: larkws.HeaderTraceID, Value: "trace-" + id},
		{Key: larkws.HeaderSum, Value: "1"},
		{Key: larkws.HeaderSeq, Value: "0"},
	}, Payload: payload}
	b, err := f.Marshal()
	if err != nil {
		return 0, nil, err
	}
	ch := make(chan larkws.Response, 1)
	c.mu.Lock()
	c.waiting[id] = ch
	c.mu.Unlock()
	c.wmu.Lock()
	err = c.sock.WriteMessage(websocket.BinaryMessage, b)
	c.wmu.Unlock()
	if err != nil {
		return 0, nil, err
	}
	select {
	case r := <-ch:
		return r.StatusCode, r.Data, nil
	case <-c.closed:
		return 0, nil, errors.New("larktest: the connection closed")
	case <-time.After(wait):
		return 0, nil, errors.New("larktest: no response")
	}
}
