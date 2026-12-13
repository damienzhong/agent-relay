// Package machine reads two facts about this Mac for the cards and the
// status messages (as the old bridge showed them): the computer's name and
// whether Kiro IDE is running. Both are read only.
package machine

import (
	"bufio"
	"bytes"
	"context"
	"os/exec"
	"strings"
	"sync"
	"time"
)

var (
	nameOnce sync.Once
	name     string
)

// ComputerName is the name in 系统设置 → 通用 → 关于本机 (scutil --get
// ComputerName), read once; "" when it cannot be read.
func ComputerName() string {
	nameOnce.Do(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, "/usr/sbin/scutil", "--get", "ComputerName")
		cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin"}
		out, err := cmd.Output()
		if err == nil {
			name = oneLine(string(out))
		}
	})
	return name
}

// kiroIDE is the IDE's main executable; its helpers have other paths.
const kiroIDE = "/Applications/Kiro.app/Contents/MacOS/Kiro"

// KiroIDERunning reports whether Kiro IDE's main process runs (ps, as the
// old bridge: pgrep does not see it). known is false when ps failed.
func KiroIDERunning(ctx context.Context) (running, known bool) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-ax", "-o", "command")
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil {
		return false, false
	}
	return IDEIn(out), true
}

// IDEIn reports whether ps output lists Kiro IDE's main process.
func IDEIn(psOut []byte) bool {
	sc := bufio.NewScanner(bytes.NewReader(psOut))
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if l == kiroIDE || strings.HasPrefix(l, kiroIDE+" ") {
			return true
		}
	}
	return false
}

func oneLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.IndexAny(s, "\r\n"); i >= 0 {
		s = s[:i]
	}
	if len([]rune(s)) > 64 {
		s = string([]rune(s)[:64])
	}
	return s
}
