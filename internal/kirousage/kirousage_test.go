package kirousage

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func loginDB(t *testing.T, token, profile string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "data.sqlite3")
	db, err := sql.Open("sqlite", path)
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	for _, q := range []string{`CREATE TABLE auth_kv (key TEXT, value TEXT)`, `CREATE TABLE state (key TEXT, value TEXT)`} {
		if _, err := db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	if token != "" {
		db.Exec(`INSERT INTO auth_kv VALUES ('kirocli:odic:token', ?)`, token)
	}
	if profile != "" {
		db.Exec(`INSERT INTO state VALUES ('api.codewhisperer.profile', ?)`, profile)
	}
	return path
}

const profile = `{"arn":"arn:aws:codewhisperer:us-east-1:123456789012:profile/ABC","profile_name":"p"}`

// The token and the profile come from kiro-cli's database; the request
// carries the profile and the token; the credits are read from the answer.
func TestFetch(t *testing.T) {
	now := time.Date(2026, 12, 12, 1, 0, 0, 0, time.UTC)
	var got *http.Request
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = r
		w.Write([]byte(`{"usageBreakdownList":[{"resourceType":"CREDIT","currentUsageWithPrecision":9577.55,"usageLimitWithPrecision":10000.0}],
			"subscriptionInfo":{"subscriptionTitle":"KIRO POWER"},"nextDateReset":1798761600.0}`))
	}))
	defer srv.Close()
	tok := `{"access_token":"secret-token","expires_at":"2026-12-12T01:47:00.5Z","region":"eu-central-1"}`
	c := Client{Database: loginDB(t, tok, profile), BaseURL: srv.URL, Now: func() time.Time { return now }}
	u, err := c.Fetch(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if u.Used != 9577.55 || u.Limit != 10000 || u.Plan != "KIRO POWER" || u.Reset.Unix() != 1798761600 {
		t.Fatalf("usage %+v", u)
	}
	if got.URL.Path != "/Get-Usage-Limits" || got.URL.Query().Get("origin") != "AI_EDITOR" ||
		!strings.HasSuffix(got.URL.Query().Get("profileArn"), "profile/ABC") || got.Header.Get("Authorization") != "Bearer secret-token" {
		t.Fatalf("request %s %v", got.URL, got.Header)
	}
	if l, _ := c.read(context.Background()); l.region != "us-east-1" {
		t.Fatalf("region from the profile, not the token: %q", l.region)
	}
	// Expired: not asked, nothing refreshed.
	c.Now = func() time.Time { return now.Add(time.Hour) }
	got = nil
	if _, err := c.Fetch(context.Background()); !errors.Is(err, ErrExpired) || got != nil {
		t.Fatalf("expired: %v %v", err, got)
	}
	// No login.
	if _, err := (Client{Database: loginDB(t, "", profile)}).Fetch(context.Background()); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no login: %v", err)
	}
	if _, err := (Client{Database: filepath.Join(t.TempDir(), "none")}).Fetch(context.Background()); !errors.Is(err, ErrNoLogin) {
		t.Fatalf("no database: %v", err)
	}
}

// A refused request names the status and never the token.
func TestFetchRefused(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusForbidden) }))
	defer srv.Close()
	tok := `{"access_token":"secret-token","expires_at":"2099-01-01T00:00:00Z"}`
	_, err := (Client{Database: loginDB(t, tok, profile), BaseURL: srv.URL}).Fetch(context.Background())
	if err == nil || !strings.Contains(err.Error(), "403") || strings.Contains(err.Error(), "secret-token") {
		t.Fatalf("err %v", err)
	}
}

func TestUsageText(t *testing.T) {
	for _, c := range []struct {
		u    *Usage
		want string
	}{
		{&Usage{Used: 842.13, Limit: 10000}, "已用 842.1 / 10000（8%）"},
		{&Usage{Used: 9634.5, Limit: 10000}, "已用 9634.5 / 10000（96%）"},
		{&Usage{Used: 12.04}, "已用 12.0"},
		{nil, ""},
	} {
		if got := c.u.Text(); got != c.want {
			t.Errorf("%+v: %q, want %q", c.u, got, c.want)
		}
	}
}
