package setup

import (
	"agentrelay/internal/appmode"
	"agentrelay/internal/task"
	"context"
	"embed"
	"encoding/json"
	"errors"
	"io"
	"log"
	"mime"
	"net"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
)

//go:embed web
var webFS embed.FS

// SessionCookie carries the session ID: HttpOnly, SameSite=Strict, path /.
const SessionCookie = "agentrelay_setup"

// CSRFHeader carries the session's anti-forgery token on every write.
const CSRFHeader = "X-AgentRelay-CSRF"

const csp = "default-src 'none'; script-src 'self'; style-src 'self'; img-src 'self' data:; media-src 'self'; connect-src 'self'; " +
	"base-uri 'none'; form-action 'none'; frame-ancestors 'none'"

// ServerOptions sets the token lifetimes; zero values use the defaults.
type ServerOptions struct {
	// Addr is where the page listens; "" is 127.0.0.1 with a port the
	// system picks. Only the walkthrough (serve --dev --page-addr) sets it.
	Addr        string
	TicketTTL   time.Duration
	SessionIdle time.Duration
	SessionMax  time.Duration
}

// Server is the setup page's HTTP server on 127.0.0.1 with a port the
// system picks (design「访问限制」).
type Server struct {
	svc    *Service
	ln     net.Listener
	http   *http.Server
	addr   string // 127.0.0.1:<port>, the only Host accepted
	origin string // http://127.0.0.1:<port>, the only Origin accepted
	auth   *authStore
	done   chan struct{}
}

// Listen starts the server.
func Listen(svc *Service, opt ServerOptions) (*Server, error) {
	if opt.TicketTTL == 0 {
		opt.TicketTTL = DefaultTicketTTL
	}
	if opt.SessionIdle == 0 {
		opt.SessionIdle = DefaultSessionIdle
	}
	if opt.SessionMax == 0 {
		opt.SessionMax = DefaultSessionMax
	}
	addr := "127.0.0.1:0"
	if opt.Addr != "" {
		addr = opt.Addr
	}
	ln, err := net.Listen("tcp4", addr)
	if err != nil {
		return nil, err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	s := &Server{svc: svc, ln: ln, addr: "127.0.0.1:" + strconv.Itoa(port), done: make(chan struct{}),
		auth: newAuthStore(svc.now, opt.TicketTTL, opt.SessionIdle, opt.SessionMax)}
	s.origin = "http://" + s.addr
	s.http = &http.Server{Handler: s, ReadHeaderTimeout: 10 * time.Second, ReadTimeout: 30 * time.Second,
		WriteTimeout: time.Minute, IdleTimeout: 2 * time.Minute,
		ErrorLog: log.New(logWriter(func(p []byte) { svc.logf("http: %s", strings.TrimSpace(string(p))) }), "", 0)}
	go func() {
		defer close(s.done)
		if err := s.http.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			svc.logf("serve: %v", err)
		}
	}()
	return s, nil
}

type logWriter func(p []byte)

func (w logWriter) Write(p []byte) (int, error) { w(p); return len(p), nil }

// Addr is 127.0.0.1:<port>.
func (s *Server) Addr() string { return s.addr }

// IssueTicket returns the setup page address with a new one-time ticket in
// the URL fragment, for control.sock (the GUI process and `agentrelay
// setup`). The fragment never reaches the server or its logs; the page
// trades it for a session and clears it.
func (s *Server) IssueTicket() (string, error) {
	t, err := s.auth.issue()
	if err != nil {
		return "", err
	}
	return s.origin + "/setup#" + t, nil
}

// Close stops the server.
func (s *Server) Close() error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	err := s.http.Shutdown(ctx)
	<-s.done
	return err
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", csp)
	h.Set("Cross-Origin-Opener-Policy", "same-origin")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	// Only the loopback address and port the server listens on: another
	// Host is DNS rebinding or a request meant for someone else.
	if r.Host != s.addr {
		s.deny(w, r, http.StatusMisdirectedRequest, "host")
		return
	}
	p := r.URL.Path
	switch {
	case p == "/":
		http.Redirect(w, r, "/setup", http.StatusSeeOther)
	case p == "/setup" || strings.HasPrefix(p, "/setup/"):
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			s.deny(w, r, http.StatusMethodNotAllowed, "method")
			return
		}
		s.static(w, r)
	case p == "/api/session":
		if r.Method != http.MethodPost {
			s.deny(w, r, http.StatusMethodNotAllowed, "method")
			return
		}
		if reason := s.sameOrigin(r); reason != "" {
			s.deny(w, r, http.StatusForbidden, reason)
			return
		}
		s.exchange(w, r)
	case strings.HasPrefix(p, "/api/"):
		sess := s.sessionOf(r)
		if sess == nil {
			s.deny(w, r, http.StatusUnauthorized, "session")
			return
		}
		if r.Method != http.MethodGet {
			if r.Method != http.MethodPost {
				s.deny(w, r, http.StatusMethodNotAllowed, "method")
				return
			}
			if reason := s.sameOrigin(r); reason != "" {
				s.deny(w, r, http.StatusForbidden, reason)
				return
			}
			if !sess.csrfOK(r.Header.Get(CSRFHeader)) {
				s.deny(w, r, http.StatusForbidden, "csrf")
				return
			}
		}
		s.api(w, r, sess)
	default:
		s.deny(w, r, http.StatusNotFound, "path")
	}
}

// sameOrigin checks a write: Origin must be this server, the fetch must be
// same-origin, and the body JSON (a cross-site form cannot send that).
func (s *Server) sameOrigin(r *http.Request) string {
	if r.Header.Get("Origin") != s.origin {
		return "origin"
	}
	if site := r.Header.Get("Sec-Fetch-Site"); site != "" && site != "same-origin" {
		return "fetch-site"
	}
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		return "content-type"
	}
	return ""
}

// deny answers a refused request. The log line has the method, the path
// and the reason, never a query, cookie, ticket or body.
func (s *Server) deny(w http.ResponseWriter, r *http.Request, status int, reason string) {
	s.svc.logf("refused %s %s: %s", r.Method, r.URL.Path, reason)
	writeJSON(w, status, map[string]string{"error": http.StatusText(status), "reason": reason})
}

func (s *Server) sessionOf(r *http.Request) *session {
	c, err := r.Cookie(SessionCookie)
	if err != nil {
		return nil
	}
	sess, ok := s.auth.session(c.Value)
	if !ok {
		return nil
	}
	return sess
}

func (s *Server) exchange(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Ticket string `json:"ticket"`
	}
	if err := readJSON(w, r, &body); err != nil {
		s.deny(w, r, http.StatusBadRequest, "body")
		return
	}
	sid, csrf, ok := s.auth.redeem(body.Ticket)
	if !ok {
		s.deny(w, r, http.StatusUnauthorized, "ticket")
		return
	}
	http.SetCookie(w, &http.Cookie{Name: SessionCookie, Value: sid, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
	// A page opened again (a new ticket) picks up checks that may have
	// gone stale while it was closed.
	s.svc.Resume()
	writeJSON(w, http.StatusOK, map[string]string{"csrf": csrf})
}

func (s *Server) api(w http.ResponseWriter, r *http.Request, sess *session) {
	ctx := r.Context()
	var err error
	switch {
	case r.URL.Path == "/api/console/teams":
		s.teams(w, r)
		return
	case r.URL.Path == planAPI:
		s.plan(w, r)
		return
	case r.URL.Path == chatAPI:
		s.chats(w, r)
		return
	case r.URL.Path == retroAPI:
		s.retro(w, r)
		return
	case r.URL.Path == memoryAPI:
		s.memory(w, r)
		return
	case r.URL.Path == modelsAPI:
		s.models(w, r)
		return
	case r.URL.Path == configAPI:
		s.config(w, r)
		return
	case r.URL.Path == delegateAPI:
		s.delegate(w, r)
		return
	case r.URL.Path == smarterAPI:
		s.smarter(w, r)
		return
	case r.URL.Path == membersAPI:
		s.members(w, r)
		return
	case r.URL.Path == evolveAPI:
		s.evolve(w, r)
		return
	case r.URL.Path == shotAPI:
		s.shot(w, r)
		return
	case r.URL.Path == toolModelsAPI:
		s.toolModels(w, r)
		return
	case r.URL.Path == pluginsAPI:
		s.pluginList(w, r)
		return
	case r.URL.Path == skillsAPI:
		s.skills(w, r)
		return
	case r.URL.Path == teamReadAPI:
		s.teamRead(w, r)
		return
	case r.URL.Path == teamPickAPI:
		s.teamPick(w, r)
		return
	case r.URL.Path == teamCheckAPI:
		s.teamCheck(w, r)
		return
	case r.URL.Path == securityAPI:
		s.securityView(w, r)
		return
	case r.URL.Path == teamButlerAPI:
		s.teamButler(w, r)
		return
	case r.URL.Path == teamSessionAPI:
		s.teamSession(w, r)
		return
	case r.URL.Path == teamDigestAPI && r.Method == http.MethodGet:
		out, err := s.svc.teamDigest(ctx)
		s.teamAnswer(w, out, err)
		return
	case r.URL.Path == peerAPI:
		s.peer(w, r)
		return
	case r.URL.Path == teamWorkAPI:
		s.teamWork(w, r)
		return
	case r.URL.Path == teamUploadAPI:
		s.teamUpload(w, r)
		return
	case r.URL.Path == teamFileAPI:
		s.teamFile(w, r)
		return
	case r.URL.Path == "/api/console" && r.Method == http.MethodGet:
		v, err := s.svc.Console(ctx)
		if err != nil {
			s.svc.logf("console: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "出错了，刷新页面再试一次。"})
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	case r.URL.Path == "/api/console/audit" && r.Method == http.MethodGet:
		before, _ := strconv.ParseInt(r.URL.Query().Get("before"), 10, 64)
		v, err := s.svc.Audit(ctx, auditFilter(r), before)
		if err != nil {
			s.svc.logf("console audit: %v", err)
			writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "出错了，刷新页面再试一次。"})
			return
		}
		writeJSON(w, http.StatusOK, v)
		return
	case r.URL.Path == "/api/console/diagnostics.zip" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "application/zip")
		w.Header().Set("Content-Disposition", `attachment; filename="agentrelay-diagnostics-`+s.svc.now().Format("20060102-150405")+`.zip"`)
		w.WriteHeader(http.StatusOK)
		if err := s.svc.WriteDiagnostics(ctx, w); err != nil {
			s.svc.logf("console diagnostics: %v", err)
		}
		return
	case r.URL.Path == "/api/console/audit.csv" && r.Method == http.MethodGet:
		w.Header().Set("Content-Type", "text/csv; charset=utf-8")
		w.Header().Set("Content-Disposition", `attachment; filename="agentrelay-audit.csv"`)
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("\ufeff")) // so spreadsheet apps read it as UTF-8
		if err := s.svc.WriteAuditCSV(ctx, w, auditFilter(r)); err != nil {
			s.svc.logf("console audit csv: %v", err)
		}
		return
	case r.URL.Path == "/api/state" && r.Method == http.MethodGet:
	case r.URL.Path == "/api/action" && r.Method == http.MethodPost:
		var a ActionRequest
		if readJSON(w, r, &a) != nil {
			s.deny(w, r, http.StatusBadRequest, "body")
			return
		}
		err = s.svc.Do(ctx, a)
	case r.URL.Path == "/api/credentials" && r.Method == http.MethodPost:
		var c struct {
			Step   string            `json:"step"`
			Values map[string]string `json:"values"`
		}
		if readJSON(w, r, &c) != nil {
			s.deny(w, r, http.StatusBadRequest, "body")
			return
		}
		err = s.svc.Credentials(ctx, c.Step, c.Values)
	default:
		s.deny(w, r, http.StatusNotFound, "path")
		return
	}
	v, verr := s.svc.View(ctx)
	if verr != nil {
		s.svc.logf("view: %v", verr)
		writeJSON(w, http.StatusInternalServerError, map[string]string{"error": "出错了，刷新页面再试一次。"})
		return
	}
	v.CSRF = sess.csrf
	out := struct {
		View
		Error string `json:"error,omitempty"`
	}{View: v}
	var we ErrWorkspace
	switch {
	case errors.As(err, &we):
		out.Error = we.Reason
	case errors.Is(err, errNoGUI):
		out.Error = "AgentRelay 的窗口进程没在运行。退出 AgentRelay，然后" + appmode.Open() + "。"
	case err != nil:
		s.svc.logf("action: %v", err)
		out.Error = "没有成功，再试一次。"
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) static(w http.ResponseWriter, r *http.Request) {
	name := strings.TrimPrefix(r.URL.Path, "/setup")
	if name == "" || name == "/" {
		name = "/index.html"
	}
	name = path.Clean(name)
	b, err := webFS.ReadFile("web" + name)
	if err != nil || strings.Contains(name, "..") {
		s.deny(w, r, http.StatusNotFound, "path")
		return
	}
	ct := map[string]string{".html": "text/html; charset=utf-8", ".js": "text/javascript; charset=utf-8",
		".css": "text/css; charset=utf-8", ".svg": "image/svg+xml", ".png": "image/png"}[path.Ext(name)]
	if ct == "" {
		ct = "application/octet-stream"
	}
	w.Header().Set("Content-Type", ct)
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(b)
	}
}

func readJSON(w http.ResponseWriter, r *http.Request, v any) error {
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10))
	if err := dec.Decode(v); err != nil {
		return err
	}
	if _, err := dec.Token(); err != io.EOF {
		return errors.New("trailing data")
	}
	return nil
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// auditFilter is the 「记录」 filter of a request; unknown values are all.
func auditFilter(r *http.Request) string {
	switch f := r.URL.Query().Get("filter"); f {
	case task.AuditFilterDenied, task.AuditFilterAsked, task.AuditFilterSettings:
		return f
	}
	return task.AuditFilterAll
}
