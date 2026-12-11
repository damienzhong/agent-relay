package setup

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
)

// oldBridgeFile is the configuration of the earlier Lark bridge
// (kiro-bridge), relative to the home folder.
const oldBridgeFile = ".kiro/lark-bot.env"

// OldBridgeApp returns the App ID the earlier Lark bridge is configured
// with, or "" (R1.7). Only the LARK_APP_ID line is kept: every other line,
// the App Secret and the owner's open_id among them, is dropped as it is
// scanned and never stored or logged.
func OldBridgeApp(home string) string {
	f, err := os.Open(filepath.Join(home, oldBridgeFile))
	if err != nil {
		return ""
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 0, 4096), 64<<10)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		line = strings.TrimPrefix(line, "export ")
		k, v, ok := strings.Cut(line, "=")
		if !ok || strings.TrimSpace(k) != "LARK_APP_ID" {
			continue
		}
		v = strings.Trim(strings.TrimSpace(v), `"'`)
		if strings.HasPrefix(v, "cli_") && len(v) <= 64 && !strings.ContainsAny(v, " \t") {
			return v
		}
		return ""
	}
	return ""
}
