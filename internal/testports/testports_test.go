package testports

import (
	"strconv"
	"strings"
	"testing"
)

func TestBand(t *testing.T) {
	t.Setenv("AGENTRELAY_PORTS", "18110-18119")
	if a, b := Band(); a != 18110 || b != 18119 {
		t.Fatalf("band %d-%d", a, b)
	}
	l := Listen(t)
	defer l.Close()
	_, port, _ := strings.Cut(l.Addr().String(), ":")
	if p, _ := strconv.Atoi(port); p < 18110 || p > 18119 {
		t.Fatalf("port %d outside the band", p)
	}
	t.Setenv("AGENTRELAY_PORTS", "junk")
	if a, b := Band(); a != 18100 || b != 18109 {
		t.Fatalf("default band %d-%d", a, b)
	}
}
