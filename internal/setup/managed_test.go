package setup

import "testing"

func TestEnrolled(t *testing.T) {
	for out, want := range map[string]bool{
		"Enrolled via DEP: No\nMDM enrollment: No\n":                   false,
		"Enrolled via DEP: Yes\nMDM enrollment: Yes (User Approved)\n": true,
		"": false,
	} {
		if got := enrolled(out); got != want {
			t.Errorf("%q: %v", out, got)
		}
	}
}
