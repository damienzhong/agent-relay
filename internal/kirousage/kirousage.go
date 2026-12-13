// Package kirousage reads the Kiro account's credits for the month
// (onboarding-console R13.1, verification/probes.md P53): the number the
// IDE's status bar shows. Only kiro-cli's own login is used, read from its
// login database read-only; the token stays in memory, is never logged and
// is never refreshed here (that would write kiro-cli's database).
package kirousage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

// Usage is the month's credits.
type Usage struct {
	Used  float64   `json:"used"`
	Limit float64   `json:"limit"` // 0: no limit given
	Plan  string    `json:"plan,omitempty"`
	Reset time.Time `json:"reset,omitempty"` // when the month's count starts again
	At    time.Time `json:"at"`              // when it was read
}

// Errors of Fetch.
var (
	ErrNoLogin = errors.New("kirousage: kiro-cli is not logged in")
	ErrExpired = errors.New("kirousage: kiro-cli's login expired; kiro-cli refreshes it on its next run")
)

// Client reads the usage. Zero values: the real endpoint and HTTP client.
type Client struct {
	// Database is kiro-cli's login database (kiroauth.Paths.Database).
	Database string
	// BaseURL replaces https://management.<region>.kiro.dev (tests).
	BaseURL string
	HTTP    *http.Client
	Now     func() time.Time
}

type login struct {
	token, arn, region string
}

// read takes the token and the profile from kiro-cli's database.
func (c Client) read(ctx context.Context) (login, error) {
	if _, err := os.Stat(c.Database); err != nil {
		return login{}, ErrNoLogin
	}
	q := url.Values{}
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(5000)")
	db, err := sql.Open("sqlite", (&url.URL{Scheme: "file", Path: c.Database, RawQuery: q.Encode()}).String())
	if err != nil {
		return login{}, errors.New("kirousage: cannot open kiro-cli's login database")
	}
	defer db.Close()
	var tok, prof string
	if err := db.QueryRowContext(ctx, `SELECT value FROM auth_kv WHERE key = 'kirocli:odic:token'`).Scan(&tok); err != nil {
		return login{}, ErrNoLogin
	}
	if err := db.QueryRowContext(ctx, `SELECT value FROM state WHERE key = 'api.codewhisperer.profile'`).Scan(&prof); err != nil {
		return login{}, errors.New("kirousage: kiro-cli has no profile")
	}
	var t struct {
		AccessToken string `json:"access_token"`
		ExpiresAt   string `json:"expires_at"`
	}
	var p struct {
		Arn string `json:"arn"`
	}
	if json.Unmarshal([]byte(tok), &t) != nil || t.AccessToken == "" {
		return login{}, ErrNoLogin
	}
	if exp, err := time.Parse(time.RFC3339Nano, t.ExpiresAt); err == nil && !exp.After(c.now()) {
		return login{}, ErrExpired
	}
	if json.Unmarshal([]byte(prof), &p) != nil {
		return login{}, errors.New("kirousage: kiro-cli's profile is unreadable")
	}
	// arn:aws:codewhisperer:<region>:<account>:profile/<id>; the token's
	// own region is not the profile's.
	parts := strings.Split(p.Arn, ":")
	if len(parts) < 6 || !regionOK(parts[3]) {
		return login{}, errors.New("kirousage: kiro-cli's profile is unreadable")
	}
	return login{token: t.AccessToken, arn: p.Arn, region: parts[3]}, nil
}

func regionOK(r string) bool {
	if r == "" || len(r) > 32 {
		return false
	}
	for _, c := range r {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
			return false
		}
	}
	return true
}

func (c Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Fetch asks the account's usage once.
func (c Client) Fetch(ctx context.Context) (Usage, error) {
	l, err := c.read(ctx)
	if err != nil {
		return Usage{}, err
	}
	base := c.BaseURL
	if base == "" {
		base = "https://management." + l.region + ".kiro.dev"
	}
	u := base + "/Get-Usage-Limits?" + url.Values{"origin": {"AI_EDITOR"}, "profileArn": {l.arn}}.Encode()
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return Usage{}, err
	}
	req.Header.Set("Authorization", "Bearer "+l.token)
	req.Header.Set("Accept", "application/json")
	hc := c.HTTP
	if hc == nil {
		hc = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := hc.Do(req)
	if err != nil {
		return Usage{}, fmt.Errorf("kirousage: %s", strings.ReplaceAll(err.Error(), l.token, "[token]"))
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return Usage{}, fmt.Errorf("kirousage: Get-Usage-Limits answered %d", resp.StatusCode)
	}
	var d struct {
		Breakdown []struct {
			Type  string   `json:"resourceType"`
			Used  *float64 `json:"currentUsageWithPrecision"`
			Limit *float64 `json:"usageLimitWithPrecision"`
		} `json:"usageBreakdownList"`
		Sub struct {
			Title string `json:"subscriptionTitle"`
		} `json:"subscriptionInfo"`
		Reset float64 `json:"nextDateReset"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 1<<20)).Decode(&d); err != nil {
		return Usage{}, errors.New("kirousage: unreadable answer")
	}
	for _, b := range d.Breakdown {
		if (b.Type == "CREDIT" || len(d.Breakdown) == 1) && b.Used != nil {
			out := Usage{Used: *b.Used, Plan: d.Sub.Title, At: c.now()}
			if b.Limit != nil {
				out.Limit = *b.Limit
			}
			if d.Reset > 0 {
				out.Reset = time.Unix(int64(d.Reset), 0)
			}
			return out, nil
		}
	}
	return Usage{}, errors.New("kirousage: no credit usage in the answer")
}

// TTL is how long a read is reused (design: cached 10 minutes).
const TTL = 10 * time.Minute

// Cache reuses a read for TTL and never makes its caller wait: a stale read
// starts a new one in the background.
type Cache struct {
	Client Client
	// Before runs before each read (the IDE login sync when the owner
	// reuses it, so the figure follows an account switched in the IDE).
	Before func(ctx context.Context)
	Logf   func(format string, args ...any)

	mu      sync.Mutex
	last    *Usage
	err     error
	at      time.Time
	running bool
}

// Get returns the last read (nil before one succeeded) and the last
// error, starting a new read when it is older than TTL.
func (c *Cache) Get() (*Usage, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.running && (c.at.IsZero() || time.Since(c.at) >= TTL) {
		c.running = true
		go c.refresh()
	}
	return c.last, c.err
}

func (c *Cache) refresh() {
	if c.Before != nil {
		c.Before(context.Background())
	}
	u, err := c.Client.Fetch(context.Background())
	c.mu.Lock()
	defer c.mu.Unlock()
	c.running, c.at, c.err = false, time.Now(), err
	if err == nil {
		c.last = &u
	} else if c.Logf != nil {
		c.Logf("kiro usage: %v", err)
	}
}

// Text is the credits as the old bridge's footer said them: 「已用 842.1 /
// 10000（8%）」, without a limit 「已用 842.1」. "" for nil.
func (u *Usage) Text() string {
	if u == nil {
		return ""
	}
	s := "已用 " + strconv.FormatFloat(u.Used, 'f', 1, 64)
	if u.Limit > 0 {
		s += " / " + strconv.FormatFloat(u.Limit, 'f', -1, 64) + "（" + strconv.Itoa(int(math.Round(u.Used*100/u.Limit))) + "%）"
	}
	return s
}
