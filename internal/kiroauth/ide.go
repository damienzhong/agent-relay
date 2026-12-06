// Package kiroauth reuses the Kiro IDE login for kiro-cli (R2.2, design
// 「Kiro 执行器」IDE 登录同步). It is an independent implementation of the
// rules of the old bridge's sync_auth.py:
//
//   - Source: the IDE's ~/.aws/sso/cache/kiro-auth-token.json and the OIDC
//     client registration next to it, named <clientIdHash>.json.
//   - Target: the rows kirocli:odic:token and kirocli:odic:device-registration
//     of the auth_kv table in kiro-cli's login database.
//   - Only an IDE login whose fingerprint changed since the last sync is
//     written. When the IDE did not change but the database differs,
//     kiro-cli refreshed the login itself and it is kept.
//   - Before writing, the database is copied with the SQLite backup API and
//     the newest few backups are kept; after writing, the rows are read back
//     and compared.
//
// Tokens only live in memory: they never appear in results, errors, logs or
// command lines. Every path is injected; nothing here knows the real ones.
package kiroauth

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// ideToken is the part of kiro-auth-token.json the sync uses.
type ideToken struct {
	AccessToken  string `json:"accessToken"`
	RefreshToken string `json:"refreshToken"`
	ExpiresAt    string `json:"expiresAt"`
	Region       string `json:"region"`
	ClientIDHash string `json:"clientIdHash"`
	StartURL     string `json:"startUrl"`
}

// ideRegistration is the OIDC client registration <clientIdHash>.json.
type ideRegistration struct {
	ClientID     string `json:"clientId"`
	ClientSecret string `json:"clientSecret"`
	ExpiresAt    string `json:"expiresAt"`
}

var clientIDHash = regexp.MustCompile(`^[0-9A-Fa-f]{16,128}$`)

// errNotLoggedIn and errUnsupported become statuses, not errors.
var (
	errNotLoggedIn = errors.New("kiroauth: the IDE is not logged in")
	errUnsupported = errors.New("kiroauth: the IDE login is not an IAM Identity Center login")
)

// readIDE reads the IDE login. Errors never carry file contents: JSON
// errors can quote input, so only fixed texts are returned.
func readIDE(tokenFile string) (ideToken, ideRegistration, error) {
	var tok ideToken
	var reg ideRegistration
	b, err := os.ReadFile(tokenFile)
	if errors.Is(err, os.ErrNotExist) {
		return tok, reg, errNotLoggedIn
	}
	if err != nil {
		return tok, reg, errors.New("kiroauth: cannot read the IDE token file")
	}
	if json.Unmarshal(b, &tok) != nil {
		return tok, reg, errors.New("kiroauth: the IDE token file is not valid JSON")
	}
	if tok.AccessToken == "" || tok.RefreshToken == "" {
		return tok, reg, errNotLoggedIn
	}
	if !clientIDHash.MatchString(tok.ClientIDHash) {
		return tok, reg, errUnsupported
	}
	if _, err := parseTime(tok.ExpiresAt); err != nil {
		return tok, reg, errors.New("kiroauth: the IDE token has no valid expiry")
	}
	b, err = os.ReadFile(filepath.Join(filepath.Dir(tokenFile), tok.ClientIDHash+".json"))
	if err != nil {
		return tok, reg, errUnsupported
	}
	if json.Unmarshal(b, &reg) != nil || reg.ClientID == "" || reg.ClientSecret == "" {
		return tok, reg, errUnsupported
	}
	return tok, reg, nil
}

// startURLOf takes the IAM Identity Center start URL from the client
// secret, a JWT whose payload field "serialized" is a JSON string with
// initiateLoginUri. It returns "" when there is none.
func startURLOf(clientSecret string) string {
	parts := strings.Split(clientSecret, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var payload struct {
		Serialized string `json:"serialized"`
	}
	if json.Unmarshal(raw, &payload) != nil || payload.Serialized == "" {
		return ""
	}
	var inner struct {
		InitiateLoginURI string `json:"initiateLoginUri"`
	}
	if json.Unmarshal([]byte(payload.Serialized), &inner) != nil {
		return ""
	}
	if !strings.HasPrefix(inner.InitiateLoginURI, "https://") {
		return ""
	}
	return inner.InitiateLoginURI
}

// parseTime reads the expiry formats the IDE and kiro-cli write. A time
// without a zone is UTC.
func parseTime(s string) (time.Time, error) {
	for _, layout := range []string{time.RFC3339Nano, "2006-01-02T15:04:05.999999999", "2006-01-02 15:04:05.999999999Z07:00"} {
		if t, err := time.Parse(layout, s); err == nil {
			return t.UTC(), nil
		}
	}
	return time.Time{}, errors.New("kiroauth: unknown time format")
}

// isoZ is the expiry format kiro-cli's rows use.
func isoZ(t time.Time) string { return t.UTC().Format("2006-01-02T15:04:05Z") }
