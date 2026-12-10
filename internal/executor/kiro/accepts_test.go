package kiro

import "testing"

// A kiro-cli at or above the verified version is accepted, so the setup page
// does not block a newer install (the run's own self-check still applies).
func TestAcceptsTheVerifiedAndNewerVersions(t *testing.T) {
	for v, want := range map[string]bool{
		"3.8.2":      true,
		"3.8.10":     true,
		"3.9.0":      true,
		"3.10.0":     true,
		"4.0.0":      true,
		"3.8.1":      false,
		"3.7.9":      false,
		"":           false,
		"x.y":        false,
		"3.8.2-beta": false,
	} {
		if got := Accepts(v); got != want {
			t.Errorf("Accepts(%q) = %v, want %v", v, got, want)
		}
	}
}
