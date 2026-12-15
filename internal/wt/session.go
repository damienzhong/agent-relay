package wt

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// sessionFile, in the profile (0700, kept from tasks like the rest of
// it), holds the dedicated Chrome's session cookies: those a site set
// without Expires/Max-Age, which Chrome keeps only while it runs. Chrome
// stops often (the login window closes once the owner logged in, headless
// Chrome stops when idle, AgentRelay or the Mac restarts), so without it a
// site that keeps its login in such a cookie wants a login again at once.
// It is written after each use and before Chrome stops, always with what
// Chrome holds then: a cookie the site deleted (logged out) is gone from
// it too. Its contents are never logged.
const sessionFile = "AgentRelay Session Cookies.json"

// sessionCookie is a cookie of Storage.getCookies, as kept.
type sessionCookie struct {
	Name         string          `json:"name"`
	Value        string          `json:"value"`
	Domain       string          `json:"domain"`
	Path         string          `json:"path"`
	Secure       bool            `json:"secure"`
	HTTPOnly     bool            `json:"httpOnly"`
	SameSite     string          `json:"sameSite,omitempty"`
	Priority     string          `json:"priority,omitempty"`
	SourceScheme string          `json:"sourceScheme,omitempty"`
	SourcePort   int             `json:"sourcePort,omitempty"`
	PartitionKey json.RawMessage `json:"partitionKey,omitempty"`
	Session      bool            `json:"session"`
}

type sessionState struct {
	Saved   time.Time       `json:"saved"`
	Cookies []sessionCookie `json:"cookies"`
}

// saveSession writes Chrome's session cookies to sessionFile (mu held);
// nothing is written when they cannot be read (the file keeps the last
// state read) or did not change.
func (b *Browser) saveSession(c *cdp) {
	if c == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	var r struct {
		Cookies []sessionCookie `json:"cookies"`
	}
	if err := c.call(ctx, "", "Storage.getCookies", nil, &r); err != nil {
		return
	}
	kept := []sessionCookie{}
	for _, k := range r.Cookies {
		if k.Session {
			kept = append(kept, k)
		}
	}
	data, err := json.Marshal(kept)
	if err != nil || bytes.Equal(data, b.savedSession) {
		return
	}
	file, err := json.Marshal(sessionState{Saved: time.Now(), Cookies: kept})
	if err != nil {
		return
	}
	path := filepath.Join(b.Dir, sessionFile)
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, file, 0o600); err != nil {
		b.logf("wt: could not keep the session cookies: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		b.logf("wt: could not keep the session cookies: %v", err)
		return
	}
	b.savedSession = data
}

// restoreSession gives a Chrome just started the session cookies of
// sessionFile, before it opens a page.
func (b *Browser) restoreSession(ctx context.Context, c *cdp) {
	raw, err := os.ReadFile(filepath.Join(b.Dir, sessionFile))
	if err != nil {
		return
	}
	var st sessionState
	if err := json.Unmarshal(raw, &st); err != nil {
		b.logf("wt: the kept session cookies are unreadable; starting without them")
		return
	}
	if data, err := json.Marshal(st.Cookies); err == nil {
		b.savedSession = data
	}
	if len(st.Cookies) == 0 {
		return
	}
	params := make([]map[string]any, 0, len(st.Cookies))
	for _, k := range st.Cookies {
		params = append(params, k.param())
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := c.call(ctx, "", "Storage.setCookies", map[string]any{"cookies": params}, nil); err == nil {
		b.logf("wt: gave Chrome back %d session cookies", len(params))
		return
	}
	// One Chrome does not take fails them all: give them one by one.
	n := 0
	for _, p := range params {
		if c.call(ctx, "", "Storage.setCookies", map[string]any{"cookies": []map[string]any{p}}, nil) == nil {
			n++
		}
	}
	b.logf("wt: gave Chrome back %d of %d session cookies", n, len(params))
}

// param is k as Storage.setCookies takes it, still without an expiry. A
// cookie for one host (its domain without a leading dot) is set by url,
// as a domain would make it one for the subdomains too.
func (k sessionCookie) param() map[string]any {
	p := map[string]any{"name": k.Name, "value": k.Value, "path": k.Path, "secure": k.Secure, "httpOnly": k.HTTPOnly}
	if strings.HasPrefix(k.Domain, ".") {
		p["domain"] = k.Domain
	} else {
		scheme := "http"
		if k.Secure || k.SourceScheme == "Secure" {
			scheme = "https"
		}
		host := k.Domain
		if k.SourcePort > 0 && !(scheme == "http" && k.SourcePort == 80) && !(scheme == "https" && k.SourcePort == 443) {
			host += ":" + strconv.Itoa(k.SourcePort)
		}
		path := k.Path
		if path == "" {
			path = "/"
		}
		p["url"] = scheme + "://" + host + path
	}
	for key, v := range map[string]string{"sameSite": k.SameSite, "priority": k.Priority, "sourceScheme": k.SourceScheme} {
		if v != "" {
			p[key] = v
		}
	}
	if k.SourcePort > 0 {
		p["sourcePort"] = k.SourcePort
	}
	if len(k.PartitionKey) > 0 && string(k.PartitionKey) != "null" {
		p["partitionKey"] = k.PartitionKey
	}
	return p
}
