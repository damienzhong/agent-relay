package dingtalk

import (
	"context"
	"errors"
	"net"
	"testing"
	"time"
)

// TestReconnects: the platform's disconnect makes the next connection come
// up before the old one is closed; a dropped connection and one that goes
// silent after the platform's pings are made anew by the silence watch;
// every reconnection calls Reconnected (card.Notifier.Retry), and messages
// keep arriving on the new connection.
func TestReconnects(t *testing.T) {
	fastTimers(t)
	f := newFixture(t)
	f.receive()
	f.push(ownerMsg("msgB1", "断线前"))

	// SYSTEM disconnect: make before break.
	if err := f.srv.Disconnect(clientA); err != nil {
		t.Fatal(err)
	}
	f.waitFor("the second connection", func() bool { return f.srv.Opens(clientA) == 2 })
	f.waitFor("the old connection closed by the client", func() bool { return f.srv.Conns(clientA) == 1 })
	f.waitFor("online again", func() bool { return f.ch.Status(clientA).Online() })
	if n := f.reconnected(); n != 1 {
		t.Fatalf("Reconnected called %d times, want 1", n)
	}
	f.push(ownerMsg("msgB2", "重连后"))

	// The platform closes the connection: nothing comes any more; with no
	// pings seen the watch waits idleNoPing.
	if err := f.srv.Drop(clientA); err != nil {
		t.Fatal(err)
	}
	f.waitFor("a connection after the drop", func() bool { return f.srv.Opens(clientA) == 3 && f.srv.Conns(clientA) == 1 })
	f.waitFor("online after the drop", func() bool { return f.ch.Status(clientA).Online() })
	f.push(ownerMsg("msgB3", "掉线后"))

	// Pings every 30 ms, then silence: three gaps (at least idleMin).
	if err := f.srv.PingEvery(clientA, 30*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	time.Sleep(200 * time.Millisecond)
	if err := f.srv.Freeze(clientA); err != nil {
		t.Fatal(err)
	}
	start := time.Now()
	f.waitFor("a connection after the silence", func() bool { return f.srv.Opens(clientA) == 4 })
	if d := time.Since(start); d > idleNoPing {
		t.Fatalf("the silence took %v to notice, more than the no-ping limit", d)
	}
	f.waitFor("the silent connection closed", func() bool { return f.srv.Conns(clientA) == 1 })
	f.waitFor("online after the silence", func() bool { return f.ch.Status(clientA).Online() })
	f.push(ownerMsg("msgB4", "静默后"))
	f.waitFor("four messages", func() bool { return len(f.got()) == 4 })
	if n := f.reconnected(); n != 3 {
		t.Fatalf("Reconnected called %d times, want 3", n)
	}
	for i, ev := range f.got() {
		if ev.BindingID != 7 {
			t.Fatalf("event %d: %+v", i, ev)
		}
	}
}

// TestConnectionFailures: wrong credentials end in the gateway's
// authFailed (bad_credentials); a gateway that does not answer is network;
// the attempts go on with a delay.
func TestConnectionFailures(t *testing.T) {
	fastTimers(t)
	f := newFixture(t)
	f.ch.Hold(clientA, "wrong-secret")
	f.waitFor("bad credentials", func() bool {
		st := f.ch.Status(clientA)
		return st.State == StateFailed && st.Code == ConnBadCredentials
	})
	if f.srv.Opens(clientA) != 0 {
		t.Fatal("a connection with the wrong secret was opened")
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	ch, err := New(Config{DB: f.db, BaseURL: dead, OAPIURL: dead})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	ch.Hold(clientA, secretA)
	deadline := time.Now().Add(20 * time.Second)
	for st := ch.Status(clientA); st.State != StateFailed || st.Code != ConnNetwork; st = ch.Status(clientA) {
		if time.Now().After(deadline) {
			t.Fatalf("status %+v", st)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func TestStartCodes(t *testing.T) {
	for _, c := range []struct {
		err  error
		code string
	}{
		{errors.New(`{"code":"authFailed","message":"鉴权失败"}`), ConnBadCredentials},
		{errors.New(`{"code":"forbidden","message":"x"}`), ConnRefused},
		{errors.New("ConnectionEndpointResponseContentEmpty"), ConnServer},
		{errors.New("AppCredentialConfigEmpty"), ConnNoSecret},
		{&net.OpError{Op: "dial", Err: errors.New("refused")}, ConnNetwork},
		{context.DeadlineExceeded, ConnNetwork},
	} {
		if got := startCode(c.err); got != c.code {
			t.Errorf("%v: %s, want %s", c.err, got, c.code)
		}
	}
}
