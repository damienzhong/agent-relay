package setup

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"sync"
	"time"
)

// Ticket and session lifetimes. A ticket only has to survive the browser
// opening; a session lasts while the page is used.
const (
	DefaultTicketTTL   = 2 * time.Minute
	DefaultSessionIdle = 2 * time.Hour
	DefaultSessionMax  = 12 * time.Hour
)

// authStore holds one-time tickets and sessions. Only SHA-256 digests of
// the tokens are kept, and none of them is ever logged.
type authStore struct {
	mu       sync.Mutex
	now      func() time.Time
	ticketTT time.Duration
	idle     time.Duration
	max      time.Duration
	tickets  map[[32]byte]time.Time // expiry
	sessions map[[32]byte]*session
}

type session struct {
	csrf    string
	created time.Time
	seen    time.Time
}

func newAuthStore(now func() time.Time, ticketTTL, idle, max time.Duration) *authStore {
	return &authStore{now: now, ticketTT: ticketTTL, idle: idle, max: max,
		tickets: map[[32]byte]time.Time{}, sessions: map[[32]byte]*session{}}
}

func token() (string, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return base64.RawURLEncoding.EncodeToString(b), nil
}

func digest(t string) [32]byte { return sha256.Sum256([]byte(t)) }

// issue makes a one-time ticket.
func (a *authStore) issue() (string, error) {
	t, err := token()
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	a.prune()
	a.tickets[digest(t)] = a.now().Add(a.ticketTT)
	return t, nil
}

// redeem trades a ticket for a new session. A ticket works once: it is
// removed whether or not it was still valid.
func (a *authStore) redeem(ticket string) (sid, csrf string, ok bool) {
	if ticket == "" || len(ticket) > 128 {
		return "", "", false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := digest(ticket)
	exp, found := a.tickets[d]
	delete(a.tickets, d)
	if !found || !a.now().Before(exp) {
		return "", "", false
	}
	var err error
	if sid, err = token(); err != nil {
		return "", "", false
	}
	if csrf, err = token(); err != nil {
		return "", "", false
	}
	now := a.now()
	a.sessions[digest(sid)] = &session{csrf: csrf, created: now, seen: now}
	return sid, csrf, true
}

// session returns the live session for sid and slides its idle timer.
func (a *authStore) session(sid string) (*session, bool) {
	if sid == "" || len(sid) > 128 {
		return nil, false
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	d := digest(sid)
	s, ok := a.sessions[d]
	if !ok {
		return nil, false
	}
	now := a.now()
	if now.Sub(s.seen) >= a.idle || now.Sub(s.created) >= a.max {
		delete(a.sessions, d)
		return nil, false
	}
	s.seen = now
	return s, true
}

func (s *session) csrfOK(got string) bool {
	return got != "" && subtle.ConstantTimeCompare([]byte(got), []byte(s.csrf)) == 1
}

func (a *authStore) prune() {
	now := a.now()
	for d, exp := range a.tickets {
		if !now.Before(exp) {
			delete(a.tickets, d)
		}
	}
	for d, s := range a.sessions {
		if now.Sub(s.seen) >= a.idle || now.Sub(s.created) >= a.max {
			delete(a.sessions, d)
		}
	}
}
