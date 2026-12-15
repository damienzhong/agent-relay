package setup

import (
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// A Mac a company manages (enrolled in MDM) usually has work data and the
// company's security software on it: the console recommends 严格模式
// there (the owner switches; nothing changes by itself).

var (
	managedOnce sync.Once
	managedMac  bool
)

// mdmStatus is `profiles status -type enrollment` (read only, no
// administrator); a variable for tests.
var mdmStatus = func(ctx context.Context) (string, error) {
	out, err := exec.CommandContext(ctx, "/usr/bin/profiles", "status", "-type", "enrollment").Output()
	return string(out), err
}

// managed reports whether this Mac is enrolled in MDM, asked once.
func managed() bool {
	managedOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		out, err := mdmStatus(ctx)
		managedMac = err == nil && enrolled(out)
	})
	return managedMac
}

func enrolled(out string) bool {
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(l, ":"); ok && strings.TrimSpace(k) == "MDM enrollment" {
			return strings.HasPrefix(strings.TrimSpace(v), "Yes")
		}
	}
	return false
}
