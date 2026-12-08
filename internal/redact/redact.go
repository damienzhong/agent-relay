// Package redact keeps credentials out of text that leaves the Mac.
//
// Redact and Truncate are the old relay path's helpers, unchanged. Screen
// is the credential screening every outbound card and message goes through
// (design「卡片」完整回复): private key blocks, common token formats, JWTs,
// key=value secrets and the raw values of the app secrets AgentRelay keeps
// in the secret file, each replaced by Hidden.
package redact

import (
	"regexp"
	"sort"
	"strings"
)

// Hidden replaces every credential found.
const Hidden = "[已隐藏]"

var secretPatterns = regexp.MustCompile(`(?i)(eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*` +
	`|sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|xox[abpr]-[A-Za-z0-9-]{10,}` +
	`|-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----` +
	`|(?:password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{6,})`)

// Redact masks common credential shapes before text leaves the machine.
// It is the old relay path's rule set; new code uses Screen.
func Redact(s string) string { return secretPatterns.ReplaceAllString(s, Hidden) }

// Truncate limits s to n runes.
func Truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…（已截断）"
}

// MinSecretLen is the shortest raw value Screen hides by value. Shorter
// values would hide ordinary words; the apps' secrets are far longer (Lark
// App Secret 32 characters, DingTalk Client Secret 64).
const MinSecretLen = 8

var (
	// keyBlock is a whole PEM or PGP private key block.
	keyBlock = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----[\s\S]*?-----END [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----`)
	// keyHead is a private key block without its end line (cut off, or
	// pasted in part): the header and the key material lines after it.
	keyHead = regexp.MustCompile(`-----BEGIN [A-Z0-9 ]*PRIVATE KEY[A-Z ]*-----(?:[ \t]*\r?\n[ \t>]*(?:[A-Za-z0-9+/=]{8,}|[A-Za-z][A-Za-z-]*:[^\n]*))*`)
	// tokens are token formats with a recognizable prefix (at the start of
	// a word, so "risk-assessment-…" is not an sk- key), JWTs, bearer
	// credentials and key=value secrets.
	tokens = regexp.MustCompile(`\beyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*` +
		`|\bgithub_pat_[A-Za-z0-9_]{20,}` +
		`|\bgh[pousr]_[A-Za-z0-9]{20,}` +
		`|\bglpat-[A-Za-z0-9_-]{20,}` +
		`|\b(?:AKIA|ASIA)[0-9A-Z]{16}` +
		`|\bsk-[A-Za-z0-9_-]{16,}` +
		`|\b[rs]k_(?:live|test)_[A-Za-z0-9]{16,}` +
		`|\bxox[abeprs]-[A-Za-z0-9-]{10,}` +
		`|\bxapp-[A-Za-z0-9-]{10,}` +
		`|\bAIza[0-9A-Za-z_-]{35}` +
		`|\bnpm_[A-Za-z0-9]{36}` +
		`|(?i:\bbearer\s+[A-Za-z0-9._~+/-]{20,}=*)` +
		`|(?i:(?:password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{6,})`)
)

// Screen returns s with credentials replaced by Hidden: the raw secret
// values given (shorter than MinSecretLen are ignored), private key blocks
// (also without their end line), token formats (GitHub ghp_ and
// github_pat_, GitLab glpat-, AWS AKIA and ASIA, sk-, Stripe, Slack xox
// and xapp-, Google AIza, npm_), JWTs, bearer credentials and key=value
// secrets. Screening text twice changes nothing more.
func Screen(s string, secrets ...string) string {
	if s == "" {
		return s
	}
	vals := make([]string, 0, len(secrets))
	for _, v := range secrets {
		if len(v) >= MinSecretLen && v != Hidden {
			vals = append(vals, v)
		}
	}
	// Longest first, so a secret that contains another is hidden whole.
	sort.Slice(vals, func(i, j int) bool { return len(vals[i]) > len(vals[j]) })
	for _, v := range vals {
		s = strings.ReplaceAll(s, v, Hidden)
	}
	s = keyBlock.ReplaceAllString(s, Hidden)
	s = keyHead.ReplaceAllString(s, Hidden)
	return tokens.ReplaceAllString(s, Hidden)
}
