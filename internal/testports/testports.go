// Package testports gives tests a local port from the band they may use:
// AGENTRELAY_PORTS ("18110-18119") when set, as an AI team member's run
// has it, else 18100–18109. Other ports may be someone else's.
package testports

import (
	"fmt"
	"net"
	"os"
	"strconv"
	"strings"
	"testing"
)

// Band is the first and last port tests may use.
func Band() (first, last int) {
	first, last = 18100, 18109
	if lo, hi, ok := strings.Cut(os.Getenv("AGENTRELAY_PORTS"), "-"); ok {
		a, err1 := strconv.Atoi(strings.TrimSpace(lo))
		b, err2 := strconv.Atoi(strings.TrimSpace(hi))
		if err1 == nil && err2 == nil && 0 < a && a <= b && b < 65536 {
			first, last = a, b
		}
	}
	return first, last
}

// Listen binds a free port of the band on 127.0.0.1.
func Listen(t testing.TB) net.Listener {
	t.Helper()
	first, last := Band()
	for p := first; p <= last; p++ {
		if l, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", p)); err == nil {
			return l
		}
	}
	t.Fatalf("no free port in %d–%d", first, last)
	return nil
}

// Closed returns the address of a port of the band where no service
// answers: every connection is dropped at once, so a client fails as it
// does on a closed port. The port stays bound until the test ends; a port
// merely released could be taken by another package's test running at the
// same time, which would then answer.
func Closed(t testing.TB) string {
	t.Helper()
	l := Listen(t)
	t.Cleanup(func() { l.Close() })
	go func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			c.Close()
		}
	}()
	return l.Addr().String()
}
