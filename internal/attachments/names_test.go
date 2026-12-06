package attachments

import (
	"strings"
	"testing"

	"agentrelay/internal/im"
)

func TestSafeName(t *testing.T) {
	long := strings.Repeat("长", 100) + ".pdf"
	cases := map[string]string{
		"周报 v2.docx":       "周报_v2.docx",
		"../../etc/passwd": ".._.._etc_passwd",
		"a/b\\c":           "a_b_c",
		"x\u200by.png":     "x_y.png",
		"\u202egnp.exe":    "_gnp.exe",
		"..":               "image",
		"":                 "image",
		"$(rm -rf).txt":    "__rm_-rf_.txt",
	}
	for in, want := range cases {
		if got := SafeName(in, im.AttachmentImage); got != want {
			t.Errorf("SafeName(%q) = %q, want %q", in, got, want)
		}
	}
	if got := SafeName("...", "file"); got != "file" {
		t.Errorf("only dots: %q", got)
	}
	got := SafeName(long, im.AttachmentFile)
	if len(got) > maxName || !strings.HasSuffix(got, ".pdf") || !strings.HasPrefix(got, "长") {
		t.Errorf("long name %q (%d bytes)", got, len(got))
	}
}

func TestCredentialName(t *testing.T) {
	for _, n := range []string{".env", ".ENV", ".env.local", "server.pem", "tls.KEY", "cert.p12", "id_rsa", "id_ed25519.pub",
		".netrc", "credentials", "credentials.json", ".git-credentials", ".npmrc"} {
		if !CredentialName(n) {
			t.Errorf("%s is not a credential name", n)
		}
	}
	for _, n := range []string{"report.txt", "env.md", "my.env.backup", "keys.txt", "photo.png", "idea.md", "credentials-guide.md"} {
		if CredentialName(n) {
			t.Errorf("%s is a credential name", n)
		}
	}
}

func TestLimitsFor(t *testing.T) {
	if l := LimitsFor("lark"); l.Image != 10<<20 || l.File != 30<<20 {
		t.Errorf("lark %+v", l)
	}
	if l := LimitsFor("dingtalk"); l.Image != 20<<20 || l.File != 20<<20 {
		t.Errorf("dingtalk %+v", l)
	}
	if l := LimitsFor("other"); l.Image != 10<<20 || l.File != 20<<20 {
		t.Errorf("unknown channel %+v", l)
	}
}

func TestExtract(t *testing.T) {
	reply := "改好了。\n【图片】/a/b c.png\n  【文件】 /x/report.pdf  \n说明里提到【文件】/not/a/request\n【文件】\n结束"
	rest, reqs := Extract(reply)
	if rest != "改好了。\n说明里提到【文件】/not/a/request\n【文件】\n结束" {
		t.Errorf("rest %q", rest)
	}
	want := []Request{{Kind: "image", Path: "/a/b c.png"}, {Kind: "file", Path: "/x/report.pdf"}}
	if len(reqs) != len(want) || reqs[0] != want[0] || reqs[1] != want[1] {
		t.Errorf("requests %+v", reqs)
	}
	if rest, reqs := Extract("只有正文"); rest != "只有正文" || reqs != nil {
		t.Errorf("plain reply %q %v", rest, reqs)
	}
	if rest, _ := Extract("结论\n【图片】/a.png\n"); rest != "结论" {
		t.Errorf("trailing marker line: %q", rest)
	}
}
