package team

import (
	"os"
	"strings"
	"testing"
)

// 约定 2：stderr 显示给用户前不含本机路径（任何根目录、~、含空格的家目录）和令牌；
// 普通文字、网址、日期不被误伤。
func TestRedactLogPaths(t *testing.T) {
	leaks := []struct{ in, secret string }{
		{"open /Library/Application Support/AgentRelay/x failed", "Application Support"},
		{"read /Library/Application Support/AgentRelay/x", "AgentRelay"},
		{"cat ~/.ssh/id_rsa: denied", ".ssh"},
		{"cat ~/.ssh/id_rsa: denied", "id_rsa"},
		{"/Users/Ming Zhong/secret dir/a", "Zhong"},
		{"/Users/Ming Zhong/secret dir/a", "secret dir"},
		{"err: /etc/hosts missing", "etc"},
		{"err: /usr/local/bin/tool missing", "usr"},
		{"/Applications/Foo.app/Contents/MacOS/foo crashed", "Applications"},
		{"path=\"/Users/Ming Zhong/x y/z\" bad", "Zhong"},
		{"see file:///Users/Ming Zhong/a/b now", "Zhong"},
		{"line1\n/Users/a/b\nline3 /srv/data/x", "srv"},
		{"/root/.aws/credentials", "aws"},
	}
	for _, c := range leaks {
		got := redactLog(c.in)
		if strings.Contains(got, c.secret) || !strings.Contains(got, "[本机路径]") {
			t.Errorf("redactLog(%q) = %q, still has %q", c.in, got, c.secret)
		}
	}
	keep := []string{
		"退出码 1，使用 and/or 重试",
		"2026/12/24 失败 5/6",
		"GET https://github.com/foo/bar 超时",
		"plain text without paths",
	}
	for _, s := range keep {
		if got := redactLog(s); got != s {
			t.Errorf("redactLog(%q) = %q, changed", s, got)
		}
	}
	// A line after a path line is not swallowed.
	if got := redactLog("/Users/a b/c\nnext line ok"); !strings.Contains(got, "next line ok") {
		t.Errorf("next line lost: %q", got)
	}
	// Tokens still hidden, together with paths.
	got := redactLog("token=abcdefghijk at /Library/Application Support/x")
	if strings.Contains(got, "abcdefghijk") || strings.Contains(got, "Application") {
		t.Errorf("token or path left: %q", got)
	}
}

// 真实家目录下的路径整条脱敏，不留 .ssh、.aws、Library 等后半段（Q1）。
func TestRedactLogRealHome(t *testing.T) {
	for _, home := range []string{os.Getenv("HOME"), "/Users/mz", "/home/dev/"} {
		if len(home) < 2 {
			continue
		}
		t.Setenv("HOME", home)
		h := strings.TrimRight(home, "/")
		for _, c := range []struct{ in, secret string }{
			{"open " + h + "/.ssh/id_rsa: denied", "id_rsa"},
			{"open " + h + "/.ssh/id_rsa: denied", ".ssh"},
			{"read " + h + "/.aws/credentials", "credentials"},
			{"read " + h + "/Library/Application Support/AgentRelay/x", "Application"},
			{"x" + h + "/.ssh/id_rsa", "ssh"},
			{"cwd=" + h, "[本机路径]x"},
		} {
			got := redactLog(c.in)
			if strings.Contains(got, c.secret) || strings.Contains(got, h) || !strings.Contains(got, "[本机路径]") {
				t.Errorf("HOME=%s redactLog(%q) = %q, still has %q", home, c.in, got, c.secret)
			}
		}
	}
}

// 全角标点、竖线、> 后面的路径也脱敏（Q2）。
func TestRedactLogFullWidthLeaders(t *testing.T) {
	for _, c := range []struct{ in, secret string }{
		{"路径：/Library/Application Support/AgentRelay/x 不存在", "Application"},
		{"（/etc/hosts）", "etc"},
		{"“/usr/local/x”", "usr"},
		{"‘/srv/data/x’", "srv"},
		{"【/opt/app/x】", "opt"},
		{"《/var/log/x》", "var"},
		{"失败，/root/.aws/credentials", "aws"},
		{"a>/etc/passwd", "passwd"},
		{"a|/etc/passwd", "passwd"},
		{"a|b >/etc/passwd", "passwd"},
	} {
		got := redactLog(c.in)
		if strings.Contains(got, c.secret) || !strings.Contains(got, "[本机路径]") {
			t.Errorf("redactLog(%q) = %q, still has %q", c.in, got, c.secret)
		}
	}
	for _, s := range []string{"（见 5/6）", "“and/or”", "路径：https://github.com/a/b"} {
		if got := redactLog(s); got != s {
			t.Errorf("redactLog(%q) = %q, changed", s, got)
		}
	}
}
