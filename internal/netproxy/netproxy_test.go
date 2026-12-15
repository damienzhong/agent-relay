package netproxy

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"
)

// scutil --proxy as a proxy app (FlClash) leaves it: HTTP, HTTPS and SOCKS
// on 127.0.0.1:7890 with its exception list.
const flclash = `<dictionary> {
  ExceptionsList : <array> {
    0 : *zhihu.com
    1 : *.local
    2 : localhost
    3 : 127.*
    4 : 10.*
    5 : 172.16.*
    6 : 172.2*
    7 : 192.168.*
    8 : 169.254/16
    9 : bad host!
  }
  FTPPassive : 1
  HTTPEnable : 1
  HTTPPort : 7890
  HTTPProxy : 127.0.0.1
  HTTPSEnable : 1
  HTTPSPort : 7890
  HTTPSProxy : 127.0.0.1
  ProxyAutoConfigEnable : 0
  SOCKSEnable : 1
  SOCKSPort : 7890
  SOCKSProxy : 127.0.0.1
}
`

func TestParse(t *testing.T) {
	s := Parse(flclash)
	want := Settings{HTTP: "127.0.0.1:7890", HTTPS: "127.0.0.1:7890",
		NoProxy: []string{"zhihu.com", ".local", "localhost", "127.0.0.0/8", "10.0.0.0/8", "172.16.0.0/16", "192.168.0.0/16"}}
	if !reflect.DeepEqual(s, want) {
		t.Fatalf("Parse = %+v\nwant %+v", s, want)
	}
	for _, c := range []struct{ name, out string }{
		{"none", "<dictionary> {\n  FTPPassive : 1\n  HTTPEnable : 0\n}\n"},
		{"disabled", strings.NewReplacer("HTTPEnable : 1", "HTTPEnable : 0", "HTTPSEnable : 1", "HTTPSEnable : 0").Replace(flclash)},
		{"bad port", strings.NewReplacer("Port : 7890", "Port : 0").Replace(flclash)},
		{"bad host", strings.NewReplacer("Proxy : 127.0.0.1", "Proxy : a b").Replace(flclash)},
		{"empty", ""},
	} {
		if s := Parse(c.out); !s.Empty() || s.NoProxy != nil {
			t.Errorf("%s: %+v", c.name, s)
		}
	}
	// HTTPS only.
	s = Parse(strings.Replace(flclash, "HTTPEnable : 1", "HTTPEnable : 0", 1))
	if s.HTTP != "" || s.HTTPS != "127.0.0.1:7890" {
		t.Errorf("https only: %+v", s)
	}
}

func TestVars(t *testing.T) {
	if v := (Settings{}).Vars(); v != nil {
		t.Fatalf("no proxy: %v", v)
	}
	s := Settings{HTTP: "127.0.0.1:7890", HTTPS: "127.0.0.1:7890", NoProxy: []string{"zhihu.com", "localhost", "10.0.0.0/8"}}
	np := "localhost,127.0.0.1,::1,zhihu.com,10.0.0.0/8"
	want := []string{"HTTPS_PROXY=http://127.0.0.1:7890", "https_proxy=http://127.0.0.1:7890",
		"HTTP_PROXY=http://127.0.0.1:7890", "http_proxy=http://127.0.0.1:7890", "NO_PROXY=" + np, "no_proxy=" + np}
	if got := s.Vars(); !reflect.DeepEqual(got, want) {
		t.Fatalf("Vars = %v\nwant %v", got, want)
	}
}

func TestFor(t *testing.T) {
	s := Parse(flclash)
	for host, want := range map[string]string{
		"runtime.us-east-1.kiro.dev": "127.0.0.1:7890",
		"zhihu.com":                  "",
		"www.zhihu.com":              "",
		"notzhihu.com":               "127.0.0.1:7890",
		"printer.local":              "",
		"localhost":                  "",
		"127.0.0.1":                  "",
		"::1":                        "",
		"10.1.2.3":                   "",
		"192.168.31.1":               "",
		"172.20.0.1":                 "127.0.0.1:7890", // 172.2* has no NO_PROXY form
	} {
		if got := s.For(host); got != want {
			t.Errorf("For(%s) = %q, want %q", host, got, want)
		}
	}
	if got := (Settings{}).For("runtime.us-east-1.kiro.dev"); got != "" {
		t.Errorf("no proxy: %q", got)
	}
}

// fakeProxy answers CONNECT with status and, for 200, relays to target.
func fakeProxy(t *testing.T, status int, target string) (addr string, connects chan string) {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	connects = make(chan string, 4)
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				req, err := http.ReadRequest(bufio.NewReader(c))
				if err != nil {
					return
				}
				connects <- req.Method + " " + req.Host
				if status != http.StatusOK {
					io.WriteString(c, "HTTP/1.1 "+strconv.Itoa(status)+" "+http.StatusText(status)+"\r\nContent-Length: 0\r\n\r\n")
					return
				}
				up, err := net.Dial("tcp", target)
				if err != nil {
					return
				}
				defer up.Close()
				io.WriteString(c, "HTTP/1.1 200 Connection established\r\n\r\n")
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	return ln.Addr().String(), connects
}

// Dial goes through the proxy's CONNECT tunnel, and a TLS handshake with
// the target works over it; a proxy that is down or refuses is ErrProxy.
func TestDial(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	defer srv.Close()
	target := srv.Listener.Addr().String()
	_, port, _ := net.SplitHostPort(target)
	addr := "model.example:" + port // resolved only by the proxy

	p, connects := fakeProxy(t, http.StatusOK, target)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	c, err := Dial(ctx, Settings{HTTPS: p}, addr)
	if err != nil {
		t.Fatal(err)
	}
	if got := <-connects; got != "CONNECT "+addr {
		t.Errorf("proxy got %q", got)
	}
	tc := tls.Client(c, &tls.Config{InsecureSkipVerify: true})
	if err := tc.HandshakeContext(ctx); err != nil {
		t.Fatalf("handshake through the tunnel: %v", err)
	}
	tc.Close()

	refused, _ := fakeProxy(t, http.StatusForbidden, target)
	if _, err := Dial(ctx, Settings{HTTPS: refused}, addr); !errors.Is(err, ErrProxy) || !strings.Contains(err.Error(), "403") {
		t.Errorf("refused: %v", err)
	}
	ln, _ := net.Listen("tcp", "127.0.0.1:0")
	down := ln.Addr().String()
	ln.Close()
	if _, err := Dial(ctx, Settings{HTTPS: down}, addr); !errors.Is(err, ErrProxy) {
		t.Errorf("down: %v", err)
	}
	// An exception goes direct, without the (down) proxy.
	c, err = Dial(ctx, Settings{HTTPS: down}, target)
	if err != nil {
		t.Fatalf("direct for 127.0.0.1: %v", err)
	}
	c.Close()
}

func TestManual(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:7890":          "127.0.0.1:7890",
		" http://127.0.0.1:7890/": "127.0.0.1:7890",
		"proxy.local:8080":        "proxy.local:8080",
		"socks5://127.0.0.1:7890": "",
		"http://u:p@host:1":       "",
		"127.0.0.1":               "",
		"host:99999":              "",
		"":                        "",
	} {
		s, err := Manual(in)
		if (err == nil) != (want != "") || s.HTTPS != want || s.HTTP != want {
			t.Errorf("%q: %+v %v", in, s, err)
		}
	}
}
