package netproxy

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"time"
)

// ErrProxy wraps a failure to reach the proxy itself or to get a tunnel
// from it, so a caller can tell「代理连不上」from「目标连不上」.
var ErrProxy = errors.New("proxy")

// Dial opens a TCP connection to addr (host:port) the way an https client
// using s would: directly when s.For(host) is "", otherwise through an
// HTTP CONNECT tunnel of that proxy. Nothing but the CONNECT line and
// Host header is sent to the proxy.
func Dial(ctx context.Context, s Settings, addr string) (net.Conn, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	var d net.Dialer
	p := s.For(host)
	if p == "" {
		return d.DialContext(ctx, "tcp", addr)
	}
	c, err := d.DialContext(ctx, "tcp", p)
	if err != nil {
		return nil, fmt.Errorf("%w %s: %v", ErrProxy, p, err)
	}
	if dl, ok := ctx.Deadline(); ok {
		c.SetDeadline(dl)
	}
	stop := context.AfterFunc(ctx, func() { c.SetDeadline(time.Unix(1, 0)) })
	defer stop()
	if _, err := fmt.Fprintf(c, "CONNECT %s HTTP/1.1\r\nHost: %s\r\n\r\n", addr, addr); err != nil {
		c.Close()
		return nil, fmt.Errorf("%w %s: %v", ErrProxy, p, err)
	}
	br := bufio.NewReader(c)
	resp, err := http.ReadResponse(br, &http.Request{Method: http.MethodConnect})
	if err != nil {
		c.Close()
		return nil, fmt.Errorf("%w %s: %v", ErrProxy, p, err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		c.Close()
		return nil, fmt.Errorf("%w %s: CONNECT %s", ErrProxy, p, resp.Status)
	}
	if br.Buffered() > 0 { // the server spoke before the TLS client hello
		c.Close()
		return nil, fmt.Errorf("%w %s: unexpected data after CONNECT", ErrProxy, p)
	}
	c.SetDeadline(time.Time{})
	return c, nil
}
