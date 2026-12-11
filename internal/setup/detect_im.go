package setup

import (
	"bytes"
	"os"
	"path/filepath"
	"regexp"
	"strings"
)

// IMApps are the chat apps installed on this Mac (第 1 屏「聊天工具」, R1.2).
// Only the defaults of the first screen come from it; the owner can pick
// any channel.
type IMApps struct {
	Lark     bool `json:"lark"`
	Feishu   bool `json:"feishu"`
	DingTalk bool `json:"dingtalk"`
}

// imBundles are the bundle IDs and bundle names of the chat apps. Lark's are
// confirmed on this Mac (verification/probes.md P50); Feishu's and
// DingTalk's are their published IDs, matched by name too.
var imBundles = []struct {
	app   string
	ids   []string
	names []string
}{
	{"lark", []string{"com.larksuite.larkApp", "com.larksuite.lark.mac"}, []string{"LarkSuite.app", "Lark.app"}},
	{"feishu", []string{"com.bytedance.macos.feishu", "com.electron.lark"}, []string{"Feishu.app", "飞书.app"}},
	{"dingtalk", []string{"com.alibaba.DingTalkMac"}, []string{"DingTalk.app", "钉钉.app"}},
}

var bundleIDRe = regexp.MustCompile(`<key>CFBundleIdentifier</key>\s*<string>([^<]+)</string>`)

// DetectIM looks for the chat apps in /Applications and ~/Applications. It
// reads only the bundles' Info.plist (the XML ones; a binary plist is
// matched by the bundle's name) and starts nothing.
func DetectIM(home string) IMApps {
	return detectIMIn([]string{"/Applications", filepath.Join(home, "Applications")})
}

func detectIMIn(dirs []string) IMApps {
	var out IMApps
	for _, dir := range dirs {
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, e := range ents {
			if !strings.HasSuffix(e.Name(), ".app") {
				continue
			}
			switch imOf(filepath.Join(dir, e.Name()), e.Name()) {
			case "lark":
				out.Lark = true
			case "feishu":
				out.Feishu = true
			case "dingtalk":
				out.DingTalk = true
			}
		}
	}
	return out
}

// imOf names the chat app of one bundle, or "".
func imOf(bundle, name string) string {
	id := ""
	if b, err := os.ReadFile(filepath.Join(bundle, "Contents", "Info.plist")); err == nil && len(b) < 1<<20 &&
		!bytes.HasPrefix(b, []byte("bplist")) {
		if m := bundleIDRe.FindSubmatch(b); m != nil {
			id = strings.TrimSpace(string(m[1]))
		}
	}
	for _, x := range imBundles {
		for _, want := range x.ids {
			if id == want {
				return x.app
			}
		}
	}
	if id != "" {
		return "" // another app that happens to have the name
	}
	for _, x := range imBundles {
		for _, n := range x.names {
			if strings.EqualFold(name, n) {
				return x.app
			}
		}
	}
	return ""
}

// defaultChannel is the channel the first screen selects (R1.2): Lark when
// Lark is installed, also next to DingTalk; DingTalk when only it is; none
// otherwise (only Feishu, or nothing), and the owner picks.
func (a IMApps) defaultChannel() string {
	switch {
	case a.Lark:
		return "lark"
	case a.DingTalk:
		return "dingtalk"
	}
	return ""
}
