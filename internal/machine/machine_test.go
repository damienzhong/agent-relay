package machine

import "testing"

func TestIDEIn(t *testing.T) {
	for out, want := range map[string]bool{
		"/sbin/launchd\n/Applications/Kiro.app/Contents/MacOS/Kiro\n":                             true,
		"/Applications/Kiro.app/Contents/MacOS/Kiro --type=renderer\n":                            true,
		"/Applications/Kiro.app/Contents/Frameworks/Kiro Helper.app/Contents/MacOS/Kiro Helper\n": false,
		"/Applications/Kiro.app/Contents/MacOS/KiroX\n":                                           false,
		"": false,
	} {
		if got := IDEIn([]byte(out)); got != want {
			t.Errorf("%q: %v, want %v", out, got, want)
		}
	}
}
