package wt

import (
	"context"
	"encoding/base32"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// RFC 6238's test values, and what the owner may paste: an otpauth://
// address or the secret alone (spaces, lower case); anything else is
// refused with what to paste.
func TestParseOTPAndCode(t *testing.T) {
	b32 := func(s string) string {
		return base32.StdEncoding.WithPadding(base32.NoPadding).EncodeToString([]byte(s))
	}
	for _, c := range []struct {
		algo, key string
		at        int64
		want      string
	}{
		{"SHA1", "12345678901234567890", 59, "94287082"},
		{"SHA1", "12345678901234567890", 1111111109, "07081804"},
		{"SHA1", "12345678901234567890", 20000000000, "65353130"},
		{"SHA256", "12345678901234567890123456789012", 59, "46119246"},
		{"SHA512", "1234567890123456789012345678901234567890123456789012345678901234", 1111111111, "99943326"},
	} {
		cfg, err := ParseOTP(fmt.Sprintf("otpauth://totp/OSL:ming?secret=%s&algorithm=%s&digits=8&period=30&issuer=OSL", b32(c.key), c.algo))
		if err != nil {
			t.Fatal(err)
		}
		if got := cfg.code(time.Unix(c.at, 0)); got != c.want {
			t.Errorf("%s at %d: %s, want %s", c.algo, c.at, got, c.want)
		}
	}
	cfg, err := ParseOTP("  gezd gnbv gy3t qojq gezd gnbv gy3t qojq ")
	if err != nil || cfg.Digits != 6 || cfg.Period != 30 || cfg.Algorithm != "SHA1" || cfg.code(time.Unix(59, 0)) != "287082" {
		t.Fatalf("secret alone: %+v %v", cfg, err)
	}
	for _, bad := range []string{"", "otpauth://hotp/x?secret=GEZDGNBVGY3TQOJQ", "not base32 !!", "GEZD", "otpauth://totp/x?secret=GEZDGNBVGY3TQOJQGEZDGNBV&digits=4"} {
		if _, err := ParseOTP(bad); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// otpSite is stabledb's login: /login/ with a user name and a password,
// then /login/2fa/ with one 「OTP验证码」 box; the right code sets the
// session. want is the code it takes now.
type otpSite struct {
	srv   *httptest.Server
	mu    sync.Mutex
	want  func() string
	codes []string
}

func newOTPSite(t *testing.T, want func() string) *otpSite {
	t.Helper()
	o := &otpSite{want: want}
	mux := http.NewServeMux()
	page := func(w http.ResponseWriter, body string) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprintf(w, `<html><head><title>StableDB</title></head><body>%s</body></html>`, body)
	}
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		if c, err := r.Cookie("session"); err != nil || c.Value != "good" {
			http.Redirect(w, r, "/login/", http.StatusFound)
			return
		}
		page(w, `<h1>库列表</h1><p>12 个库</p>`)
	})
	mux.HandleFunc("/login/", func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPost {
			r.ParseForm()
			if r.Form.Get("username") == "me@corp" && r.Form.Get("password") == "right" {
				http.Redirect(w, r, "/login/2fa/", http.StatusFound)
				return
			}
		}
		page(w, `<form method="post" class="login-form"><label>Username</label><input type="text" name="username" class="login-input">
			<label>Password</label><input type="password" name="password" class="login-input"><button type="submit">登录</button>
			<button type="button">使用BOSS登录</button></form>`)
	})
	mux.HandleFunc("/login/2fa/", func(w http.ResponseWriter, r *http.Request) {
		msg := ""
		if r.Method == http.MethodPost {
			r.ParseForm()
			o.mu.Lock()
			o.codes = append(o.codes, r.Form.Get("otp_token"))
			o.mu.Unlock()
			if r.Form.Get("otp_token") == o.want() {
				http.SetCookie(w, &http.Cookie{Name: "session", Value: "good", Path: "/"})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
			msg = `<div class="alert">验证码错误</div>`
		}
		page(w, `<form method="post" class="login-form">`+msg+`<label>OTP验证码</label><input type="text" name="otp_token" class="login-input">
			<button type="submit">验证</button></form>`)
	})
	o.srv = httptest.NewServer(mux)
	t.Cleanup(o.srv.Close)
	return o
}

func (o *otpSite) sent() []string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return append([]string(nil), o.codes...)
}

// 用密钥自动算: the login fills the code worked out from the secret, the
// secret is only in the secret file; 不处理: it stops on the code page and
// says where to set it.
func TestOTPLoginWithTheSecret(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settle = 300 * time.Millisecond
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cfg, _ := ParseOTP(secret)
	site := newOTPSite(t, func() string { return cfg.code(time.Now()) })
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp", "password": "right"})
	act(t, s, map[string]string{"op": "save_site", "id": "stabledb", "name": "StableDB", "url": site.srv.URL, "env": EnvNonProd, "account": "db"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	r := s.Do(ctx, Request{Cmd: "text", Site: "stabledb"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "要填 OTP 验证码") || !strings.Contains(r.Text, "二次验证") {
		t.Fatalf("without 二次验证: %+v", r)
	}
	if _, err := s.Action(ctx, map[string]string{"op": "save_account", "old_id": "db", "id": "db", "name": "StableDB", "kind": LoginForm,
		"username": "me@corp", "two_factor": TwoFactorTOTP}); err == nil || !strings.Contains(err.Error(), "OTP 密钥") {
		t.Fatalf("totp without a secret: %v", err)
	}
	act(t, s, map[string]string{"op": "save_account", "old_id": "db", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp",
		"two_factor": TwoFactorTOTP, "otp": "otpauth://totp/StableDB:me?secret=" + secret + "&issuer=StableDB"})
	if v := s.View(ctx); !v.Accounts[0].HasOTP || v.Accounts[0].TwoFactor != TwoFactorTOTP {
		t.Fatalf("view %+v", v.Accounts[0])
	}
	r = s.Do(ctx, Request{Cmd: "text", Site: "stabledb"}, Caller{})
	if r.Code != ExitOK || !strings.Contains(r.Text, "12 个库") {
		t.Fatalf("with the secret: %+v (codes sent %q)", r, site.sent())
	}
	// Saved again without the box filled: the secret stays; another
	// choice drops it.
	act(t, s, map[string]string{"op": "save_account", "old_id": "db", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp", "two_factor": TwoFactorTOTP})
	if _, ok := s.otpOf("db"); !ok {
		t.Fatal("the secret went on a save that left it alone")
	}
	act(t, s, map[string]string{"op": "save_account", "old_id": "db", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp", "two_factor": TwoFactorAsk})
	if _, ok := s.otpOf("db"); ok {
		t.Fatal("the secret stayed after 每次问我要")
	}
}

// 每次问我要验证码: the AI's command waits for the owner's code (asked in
// the notification chat and listed in 等你处理), the phone's reply goes to
// it; a background check does not ask and holds nothing back.
func TestOTPLoginAsksTheOwner(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settle = 300 * time.Millisecond
	site := newOTPSite(t, func() string { return "246810" })
	s, _, _ := newService(t)
	var asked []string
	var mu sync.Mutex
	s.cfg.AskCode = func(_ context.Context, text string) { mu.Lock(); asked = append(asked, text); mu.Unlock() }
	act(t, s, map[string]string{"op": "save_account", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp", "password": "right", "two_factor": TwoFactorAsk})
	act(t, s, map[string]string{"op": "save_site", "id": "stabledb", "name": "StableDB", "url": site.srv.URL, "env": EnvNonProd, "account": "db"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	// A background check: no question, and the AI's command right after
	// still logs in.
	if ch := s.check(ctx, func() Site { st, _ := s.st.get().Site("stabledb"); return st }()); ch.State != "login" || !strings.Contains(ch.Text, "后台检查时不问你要") {
		t.Fatalf("background check %+v", ch)
	}
	if s.CodeWanted("246810") {
		t.Fatal("a code is wanted with nobody waiting")
	}
	done := make(chan Reply, 1)
	go func() { done <- s.Do(ctx, Request{Cmd: "text", Site: "stabledb"}, Caller{Phone: true}) }()
	waitUntil(t, "the login asks for the code", 60*time.Second, func() bool { return len(s.Codes()) == 1 })
	if v := s.View(ctx); len(v.Codes) != 1 || v.Codes[0].Site != "stabledb" {
		t.Fatalf("console %+v", v.Codes)
	}
	waitUntil(t, "the notification", 5*time.Second, func() bool { mu.Lock(); defer mu.Unlock(); return len(asked) == 1 })
	if !strings.Contains(asked[0], "直接回复验证码") {
		t.Fatalf("asked %q", asked[0])
	}
	if s.CodeWanted("你好") || !s.CodeWanted("验证码 246810") || !s.CodeWanted("246810") {
		t.Fatal("CodeWanted")
	}
	if msg := s.AnswerCode("246810"); !strings.Contains(msg, "正在用这个验证码登录") {
		t.Fatalf("answer %s", msg)
	}
	r := <-done
	if r.Code != ExitOK || !strings.Contains(r.Text, "12 个库") {
		t.Fatalf("after the code: %+v (sent %q)", r, site.sent())
	}
	if len(s.Codes()) != 0 {
		t.Fatal("the request stayed")
	}
	if _, err := s.Action(ctx, map[string]string{"op": "answer_code", "id": "1", "code": "246810"}); err == nil {
		t.Fatal("a code for a login that no longer waits was taken")
	}
}

// Nobody answers: the command ends with what happened, and 等你处理 is
// empty again.
func TestOTPAskTimesOut(t *testing.T) {
	needChrome(t)
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	settle = 300 * time.Millisecond
	old := CodeWait
	CodeWait = 12 * time.Second
	t.Cleanup(func() { CodeWait = old })
	site := newOTPSite(t, func() string { return "1" })
	s, _, _ := newService(t)
	act(t, s, map[string]string{"op": "save_account", "id": "db", "name": "StableDB", "kind": LoginForm, "username": "me@corp", "password": "right", "two_factor": TwoFactorAsk})
	act(t, s, map[string]string{"op": "save_site", "id": "stabledb", "name": "StableDB", "url": site.srv.URL, "env": EnvNonProd, "account": "db"})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	r := s.Do(ctx, Request{Cmd: "text", Site: "stabledb"}, Caller{})
	if r.Code != ExitLogin || !strings.Contains(r.Text, "没收到你的验证码") || len(s.Codes()) != 0 || len(site.sent()) != 0 {
		t.Fatalf("%+v codes %v sent %q", r, s.Codes(), site.sent())
	}
}
