package redact

import (
	"strings"
	"testing"
)

// The old relay path's behavior, moved here with the functions.
func TestRedactAndTruncateUnchanged(t *testing.T) {
	in := "a eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxMjM0In0.abc sk-abcdefghijklmnopqrstu password: hunter22 b"
	out := Redact(in)
	for _, bad := range []string{"eyJhbGci", "sk-abcdef", "hunter22"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q not redacted: %s", bad, out)
		}
	}
	if got := Truncate("一二三四", 2); got != "一二…（已截断）" {
		t.Errorf("Truncate = %q", got)
	}
	if got := Truncate("一二", 2); got != "一二" {
		t.Errorf("Truncate = %q", got)
	}
	// Redact keeps its narrower rule set: github_pat_ was never one of them.
	if got := Redact("github_pat_11ABCDEFG0123456789abcdefghij"); !strings.Contains(got, "github_pat_") {
		t.Errorf("Redact changed: %q", got)
	}
}

// Synthetic credentials only: none of these is a real key or token.
const (
	syntheticKey = "-----BEGIN OPENSSH PRIVATE KEY-----\n" +
		"b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW\n" +
		"QyNTUxOQAAACBzeW50aGV0aWMtdGVzdC1rZXktbm90LXJlYWwtYXQtYWxsAAAAKHN5bnRo\n" +
		"-----END OPENSSH PRIVATE KEY-----"
	syntheticGHP    = "ghp_SyntheticToken0123456789abcdefABCD"
	syntheticSecret = "Synth3ticAppS3cretValue-NotReal-42"
)

func TestScreenHidesCredentials(t *testing.T) {
	cases := map[string]string{
		"pem":         syntheticKey,
		"pem-rsa":     "-----BEGIN RSA PRIVATE KEY-----\nMIIEowIBAAKCAQEAsynthetic\n-----END RSA PRIVATE KEY-----",
		"pgp":         "-----BEGIN PGP PRIVATE KEY BLOCK-----\n\nlQOYBF5ynthetic00000\n-----END PGP PRIVATE KEY BLOCK-----",
		"pem-cut":     "-----BEGIN PRIVATE KEY-----\nMIIEvQIBADANBgkqhkiG9w0BAQEFAASCBKcwggSjAgEAAoIBAQC5ynthetic\nMIIEvQIBADANBgkqhkiG9w0Bsynthetic",
		"ghp":         syntheticGHP,
		"gho":         "gho_SyntheticToken0123456789abcdef",
		"github_pat":  "github_pat_11SYNTHETIC0_abcdefghijklmnopqrstuvwxyz0123456789",
		"glpat":       "glpat-Synthetic0123456789ab",
		"akia":        "AKIASYNTHETIC0000000",
		"asia":        "ASIASYNTHETIC0000000",
		"sk":          "sk-proj-Synthetic0123456789abcdef",
		"stripe":      "sk_live_Synthetic0123456789ab",
		"slack":       "xoxb-123456789012-Synthetic0123",
		"slack-app":   "xapp-1-A0SYNTHETIC-123-abcdef",
		"google":      "AIzaSyA-Synthetic0123456789abcdefghijklm",
		"npm":         "npm_Synthetic0123456789abcdefghijklmnopqr",
		"jwt":         "eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiJzeW50aGV0aWMifQ.c2lnbmF0dXJl",
		"bearer":      "Authorization: Bearer Synthetic0123456789abcdefXYZ",
		"assignment":  "API_KEY=synthetic-value-123",
		"raw-secret":  "the app secret is " + syntheticSecret + " ok",
		"raw-in-word": "x" + syntheticSecret + "y",
	}
	for name, in := range cases {
		out := Screen("前 "+in+" 后", syntheticSecret)
		if !strings.Contains(out, Hidden) {
			t.Errorf("%s: nothing hidden: %q", name, out)
		}
		for _, frag := range []string{"Synthetic0123", "synthetic-value", syntheticSecret, "b3BlbnNzaC1rZXkt", "MIIE", "lQOYBF5", "c2lnbmF0dXJl"} {
			if strings.Contains(out, frag) {
				t.Errorf("%s: %q left in %q", name, frag, out)
			}
		}
		if !strings.HasPrefix(out, "前 ") {
			t.Errorf("%s: text before the credential lost: %q", name, out)
		}
		if again := Screen(out, syntheticSecret); again != out {
			t.Errorf("%s: screening twice changed %q to %q", name, out, again)
		}
	}
}

func TestScreenKeepsOrdinaryText(t *testing.T) {
	for _, s := range []string{
		"周报写好了：本周 3 件进展、2 个待办、1 个风险。",
		"go test ./payment/... 通过（42 个），分支 ar/14/payment-dedup",
		"把 token 刷新逻辑改到 auth.go 里",
		"See https://github.com/owner/repo/compare/main...ar/3/fix?expand=1",
		"-----BEGIN CERTIFICATE-----\nMIIBszCCAVmgAwIBAgIUsynthetic\n-----END CERTIFICATE-----",
		"短密钥不按原值隐藏：abc",
		"a risk-assessment-for-the-project table",
	} {
		if got := Screen(s, "abc", ""); got != s {
			t.Errorf("Screen changed ordinary text:\n in: %q\nout: %q", s, got)
		}
	}
}

func TestScreenLongestSecretFirst(t *testing.T) {
	short, long := "Synthetic-Secret", "Synthetic-Secret-Longer-Value"
	got := Screen("a "+long+" b "+short, short, long)
	if got != "a "+Hidden+" b "+Hidden {
		t.Errorf("Screen = %q", got)
	}
}
