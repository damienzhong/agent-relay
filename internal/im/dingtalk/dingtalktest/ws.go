package dingtalktest

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gorilla/websocket"
)

// Frame topics and types of the Stream protocol.
const (
	TopicBotMessage = "/v1.0/im/bot/messages/get"
	typeCallback    = "CALLBACK"
	typeSystem      = "SYSTEM"
)

type frame struct {
	SpecVersion string            `json:"specVersion"`
	Type        string            `json:"type"`
	Headers     map[string]string `json:"headers"`
	Data        string            `json:"data"`
}

// Ack is a client's acknowledgement of a frame.
type Ack struct {
	Code    int               `json:"code"`
	Headers map[string]string `json:"headers"`
	Message string            `json:"message"`
	Data    string            `json:"data"`
}

// Conn is one Stream connection of an app.
type Conn struct {
	App string

	ws     *websocket.Conn
	wmu    sync.Mutex
	mu     sync.Mutex
	waits  map[string]chan Ack
	closed chan struct{}
	once   sync.Once
	frozen bool
}

func (c *Conn) close() {
	c.once.Do(func() {
		close(c.closed)
		c.ws.Close()
	})
}

func (c *Conn) write(f frame) error {
	b, err := json.Marshal(f)
	if err != nil {
		return err
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	_ = c.ws.SetWriteDeadline(time.Now().Add(5 * time.Second))
	return c.ws.WriteMessage(websocket.TextMessage, b)
}

// connect is the websocket endpoint: GET /connect?ticket=….
func (s *Server) connect(w http.ResponseWriter, r *http.Request) {
	ticket := r.URL.Query().Get("ticket")
	s.mu.Lock()
	app, ok := s.tickets[ticket]
	delete(s.tickets, ticket)
	s.mu.Unlock()
	if !ok {
		http.Error(w, "bad ticket", http.StatusForbidden)
		return
	}
	ws, err := s.up.Upgrade(w, r, nil)
	if err != nil {
		return
	}
	c := &Conn{App: app, ws: ws, waits: map[string]chan Ack{}, closed: make(chan struct{})}
	s.mu.Lock()
	s.conns[app] = append(s.conns[app], c)
	s.mu.Unlock()
	go s.read(c)
}

// read takes the client's acknowledgements until the connection ends.
func (s *Server) read(c *Conn) {
	defer func() {
		c.close()
		s.mu.Lock()
		cs := s.conns[c.App]
		for i, x := range cs {
			if x == c {
				s.conns[c.App] = append(cs[:i:i], cs[i+1:]...)
				break
			}
		}
		s.mu.Unlock()
	}()
	for {
		_, data, err := c.ws.ReadMessage()
		if err != nil {
			return
		}
		var a Ack
		if json.Unmarshal(data, &a) != nil {
			continue
		}
		id := a.Headers["messageId"]
		c.mu.Lock()
		ch := c.waits[id]
		delete(c.waits, id)
		c.mu.Unlock()
		if ch != nil {
			ch <- a
		}
	}
}

// latest is app's newest open connection.
func (s *Server) latest(app string) (*Conn, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	cs := s.conns[app]
	if len(cs) == 0 {
		return nil, errors.New("dingtalktest: no connection of " + app)
	}
	return cs[len(cs)-1], nil
}

// Conns is how many connections of app are open.
func (s *Server) Conns(app string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return len(s.conns[app])
}

// WaitConns waits up to 20 seconds until app has n open connections.
func (s *Server) WaitConns(app string, n int) error {
	deadline := time.Now().Add(20 * time.Second)
	for s.Conns(app) != n {
		if time.Now().After(deadline) {
			return errors.New("dingtalktest: " + app + " did not get to " + strconv.Itoa(n) + " connections")
		}
		time.Sleep(5 * time.Millisecond)
	}
	return nil
}

// send writes a frame to app's newest connection and waits for its
// acknowledgement (up to 5 seconds) when wait is set.
func (s *Server) send(app, typ, topic, data string, wait bool) (Ack, error) {
	c, err := s.latest(app)
	if err != nil {
		return Ack{}, err
	}
	s.mu.Lock()
	id := "frame-" + strconv.Itoa(s.next())
	s.mu.Unlock()
	ch := make(chan Ack, 1)
	if wait {
		c.mu.Lock()
		c.waits[id] = ch
		c.mu.Unlock()
	}
	f := frame{SpecVersion: "1.0", Type: typ, Data: data, Headers: map[string]string{"topic": topic, "messageId": id,
		"contentType": "application/json", "time": strconv.FormatInt(time.Now().UnixMilli(), 10)}}
	if err := c.write(f); err != nil {
		return Ack{}, err
	}
	if !wait {
		return Ack{}, nil
	}
	select {
	case a := <-ch:
		return a, nil
	case <-c.closed:
		return Ack{}, errors.New("dingtalktest: connection closed before the acknowledgement")
	case <-time.After(5 * time.Second):
		return Ack{}, errors.New("dingtalktest: no acknowledgement")
	}
}

// Push delivers a bot message callback with data (a robot message's JSON)
// on app's newest connection and returns the acknowledgement's code.
func (s *Server) Push(app string, data []byte) (int, error) {
	a, err := s.send(app, typeCallback, TopicBotMessage, string(data), true)
	return a.Code, err
}

// Ping sends a SYSTEM ping and returns the acknowledgement (its data must
// be the ping's opaque data).
func (s *Server) Ping(app, opaque string) (Ack, error) {
	return s.send(app, typeSystem, "ping", `{"opaque":"`+opaque+`"}`, true)
}

// Disconnect sends a SYSTEM disconnect on app's newest connection; the
// platform closes it 10 seconds later, here only when the client does not.
func (s *Server) Disconnect(app string) error {
	c, err := s.latest(app)
	if err != nil {
		return err
	}
	if _, err := s.send(app, typeSystem, "disconnect", `{"reason":"connection is expired"}`, false); err != nil {
		return err
	}
	go func() {
		select {
		case <-c.closed:
		case <-time.After(10 * time.Second):
			c.close()
		}
	}()
	return nil
}

// Drop closes app's newest connection from the platform's side.
func (s *Server) Drop(app string) error {
	c, err := s.latest(app)
	if err != nil {
		return err
	}
	c.close()
	return nil
}

// PingEvery makes app's newest connection get a SYSTEM ping every d until
// it closes or Freeze stops it.
func (s *Server) PingEvery(app string, d time.Duration) error {
	c, err := s.latest(app)
	if err != nil {
		return err
	}
	go func() {
		t := time.NewTicker(d)
		defer t.Stop()
		for n := 0; ; n++ {
			select {
			case <-c.closed:
				return
			case <-t.C:
			}
			c.mu.Lock()
			frozen := c.frozen
			c.mu.Unlock()
			if frozen {
				return
			}
			f := frame{SpecVersion: "1.0", Type: typeSystem, Data: `{"opaque":"p` + strconv.Itoa(n) + `"}`,
				Headers: map[string]string{"topic": "ping", "messageId": "ping-" + strconv.Itoa(n), "contentType": "application/json"}}
			if c.write(f) != nil {
				return
			}
		}
	}()
	return nil
}

// Freeze makes app's newest connection go silent: open, but nothing is
// sent on it any more (a connection that died without the client
// noticing).
func (s *Server) Freeze(app string) error {
	c, err := s.latest(app)
	if err != nil {
		return err
	}
	c.mu.Lock()
	c.frozen = true
	c.mu.Unlock()
	return nil
}
