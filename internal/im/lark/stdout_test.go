package lark

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/store"
)

func TestFilterSDKLines(t *testing.T) {
	in := "first line\ntenant brand: lark\n2026/12/07 09:00:00 [Info] [event-dispatch is ready]\nlast line without newline"
	var out strings.Builder
	FilterSDKLines(strings.NewReader(in), &out)
	if out.String() != "first line\nlast line without newline" {
		t.Fatalf("%q", out.String())
	}
}

// Guard test, in a child process (the filter replaces the process's
// standard output): the SDK's lines (the event dispatcher's, made by New,
// and the registration's tenant brand line) never reach standard output;
// other lines do, in order.
func TestSDKStdoutLinesAreHidden(t *testing.T) {
	if os.Getenv("AGENTRELAY_LARK_STDOUT_CHILD") == "1" {
		stdoutChild(t)
		return
	}
	cmd := exec.Command(os.Args[0], "-test.run=^TestSDKStdoutLinesAreHidden$", "-test.count=1")
	cmd.Env = append(os.Environ(), "AGENTRELAY_LARK_STDOUT_CHILD=1", "AGENTRELAY_LARK_STDOUT_DIR="+t.TempDir())
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("child: %v\n%s", err, out)
	}
	s := string(out)
	if strings.Contains(s, "tenant brand") || strings.Contains(s, "event-dispatch is ready") {
		t.Fatalf("SDK lines on standard output:\n%s", s)
	}
	if !strings.Contains(s, "kept: before\nkept: after\n") {
		t.Fatalf("other lines missing:\n%s", s)
	}
}

func stdoutChild(t *testing.T) {
	db, err := store.Open(filepath.Join(os.Getenv("AGENTRELAY_LARK_STDOUT_DIR"), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	fmt.Println("kept: before")
	ch, err := New(Config{DB: db})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	fmt.Printf("tenant brand: %s\n", "lark") // what registration.RegisterApp prints
	fmt.Println("kept: after")
	FlushStdout()
}
