package executor

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAtLeast(t *testing.T) {
	for _, c := range []struct {
		v, min string
		want   bool
	}{
		{"2.1.346", "2.1.346", true}, {"2.1.400", "2.1.346", true}, {"2.2.0", "2.1.346", true}, {"3.0.0", "2.1.346", true},
		{"2.10.0", "2.9.0", true}, {"2.2", "2.1.346", true}, {"3", "2.1.346", true}, {"2.1.346.1", "2.1.346", true},
		{"2.1.345", "2.1.346", false}, {"2.1", "2.1.346", false}, {"1.9.999", "2.1.346", false},
		{"0.178.0-alpha.5", "0.174.0", true}, {"0.174.0-alpha.2", "0.174.0", false}, {"0.174.0", "0.174.0-alpha.2", true},
		{"3.9.0+abc", "3.8.2", true}, {"3.8.2+abc", "3.8.2", true}, {"3.9.0-beta.1+abc", "3.8.2", true},
		{"", "3.8.2", false}, {"x.y", "3.8.2", false}, {"4.x", "3.8.2", false}, {"4.0.", "3.8.2", false}, {"-4.0.0", "3.8.2", false},
		{"4.0.0-", "3.8.2", false}, {"4.0.0+", "3.8.2", false}, {"v4.0.0", "3.8.2", false},
	} {
		if got := AtLeast(c.v, c.min); got != c.want {
			t.Errorf("AtLeast(%q, %q) = %v", c.v, c.min, got)
		}
	}
}

func TestBrewCurrent(t *testing.T) {
	prefix := t.TempDir()
	link := filepath.Join(prefix, "bin", "codex")
	saved := filepath.Join(prefix, "Caskroom", "codex", "0.174.0", "bin", "codex")
	if got := BrewCurrent(saved, "codex"); got != "" {
		t.Errorf("no link: %q", got)
	}
	os.MkdirAll(filepath.Dir(link), 0o700)
	os.WriteFile(link, nil, 0o700)
	for path, want := range map[string]string{saved: link, filepath.Join(prefix, "Cellar", "codex", "1", "bin", "codex"): link,
		filepath.Join(prefix, "elsewhere", "codex"): ""} {
		if got := BrewCurrent(path, "codex"); got != want {
			t.Errorf("BrewCurrent(%q) = %q, want %q", path, got, want)
		}
	}
}
