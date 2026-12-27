package custom

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/testports"
)

// minimalPDF is a one-page PDF with the text.
func minimalPDF(text string) []byte {
	stream := "BT /F1 24 Tf 72 720 Td (" + text + ") Tj ET"
	objs := []string{
		"<< /Type /Catalog /Pages 2 0 R >>",
		"<< /Type /Pages /Kids [3 0 R] /Count 1 >>",
		"<< /Type /Page /Parent 2 0 R /MediaBox [0 0 612 792] /Contents 4 0 R /Resources << /Font << /F1 5 0 R >> >> >>",
		fmt.Sprintf("<< /Length %d >>\nstream\n%s\nendstream", len(stream), stream),
		"<< /Type /Font /Subtype /Type1 /BaseFont /Helvetica >>",
	}
	var b strings.Builder
	b.WriteString("%PDF-1.4\n")
	var offs []int
	for i, o := range objs {
		offs = append(offs, b.Len())
		fmt.Fprintf(&b, "%d 0 obj\n%s\nendobj\n", i+1, o)
	}
	x := b.Len()
	fmt.Fprintf(&b, "xref\n0 %d\n0000000000 65535 f \n", len(objs)+1)
	for _, o := range offs {
		fmt.Fprintf(&b, "%010d 00000 n \n", o)
	}
	fmt.Fprintf(&b, "trailer\n<< /Size %d /Root 1 0 R >>\nstartxref\n%d\n%%%%EOF\n", len(objs)+1, x)
	return []byte(b.String())
}

// PDF and Word files are read as their text.
func TestDocumentText(t *testing.T) {
	dir := t.TempDir()
	pdf := filepath.Join(dir, "a.pdf")
	os.WriteFile(pdf, minimalPDF("Synthetic PDF text"), 0o600)
	if text, ok, err := documentText(pdf); !ok || err != nil || !strings.Contains(text, "Synthetic PDF text") {
		t.Fatalf("pdf: %q %v %v", text, ok, err)
	}
	txt := filepath.Join(dir, "a.txt")
	os.WriteFile(txt, []byte("合成的 Word 文字"), 0o600)
	if out, err := exec.Command("/usr/bin/textutil", "-convert", "docx", txt, "-output", filepath.Join(dir, "a.docx")).CombinedOutput(); err != nil {
		t.Fatalf("textutil: %v %s", err, out)
	}
	if text, ok, err := documentText(filepath.Join(dir, "a.docx")); !ok || err != nil || !strings.Contains(text, "合成的 Word 文字") {
		t.Fatalf("docx: %q %v %v", text, ok, err)
	}
	if _, ok, _ := documentText(txt); ok {
		t.Fatal("a .txt is not a document")
	}
	os.WriteFile(filepath.Join(dir, "bad.pdf"), []byte("not a pdf"), 0o600)
	if _, ok, err := documentText(filepath.Join(dir, "bad.pdf")); !ok || err == nil {
		t.Fatalf("a broken pdf: %v %v", ok, err)
	}
}

func writePNG(t *testing.T, path string, side int) {
	t.Helper()
	// A 1×1 PNG, then sips makes it the size wanted.
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0, 0, 0, 0x0d, 0x49, 0x48, 0x44, 0x52, 0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0, 0x1f, 0x15, 0xc4, 0x89, 0, 0, 0, 0x0d, 0x49, 0x44, 0x41, 0x54, 0x78, 0xda, 0x63, 0xf8, 0xcf, 0xc0, 0xf0, 0x1f, 0, 5, 0, 1, 0xff, 0x89, 0x99, 0x3d, 0x1d, 0, 0, 0, 0, 0x49, 0x45, 0x4e, 0x44, 0xae, 0x42, 0x60, 0x82}
	os.WriteFile(path, png, 0o600)
	if side > 1 {
		if out, err := exec.Command("/usr/bin/sips", "-z", fmt.Sprint(side), fmt.Sprint(side), path).CombinedOutput(); err != nil {
			t.Fatalf("sips: %v %s", err, out)
		}
	}
}

// HEIC goes as a JPEG; a picture wider than 8192 pixels is shrunk first.
func TestImageConversion(t *testing.T) {
	dir := t.TempDir()
	png := filepath.Join(dir, "a.png")
	writePNG(t, png, 64)
	heic := filepath.Join(dir, "a.heic")
	if out, err := exec.Command("/usr/bin/sips", "-s", "format", "heic", png, "--out", heic).CombinedOutput(); err != nil {
		t.Skipf("this Mac cannot write HEIC: %v %s", err, out)
	}
	if u := dataURL(heic, dir); !strings.HasPrefix(u, "data:image/jpeg;base64,") {
		t.Fatalf("heic: %.40q", u)
	}
	big := filepath.Join(dir, "big.png")
	writePNG(t, big, 9000)
	if !tooWide(big) {
		t.Fatal("9000 pixels is not too wide")
	}
	if u := dataURL(big, dir); !strings.HasPrefix(u, "data:image/jpeg;base64,") {
		t.Fatalf("big: %.40q", u)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, "agentrelay-image-*")); len(left) != 0 {
		t.Errorf("converted files left: %v", left)
	}
}

// A model that does not see images: another model turns the picture into
// text, and the reply says so.
func TestImagesToText(t *testing.T) {
	f := newFake(t, func(n int, body map[string]any) (int, string) {
		if body["model"] == "vision-1" {
			return 200, final("一张登录页截图，按钮写着「登录」。")
		}
		return 200, final("看到了")
	})
	s := newSetup(t, f, "纯文字", "text-1")
	st, _ := s.ex.Models.Load()
	m := st.Models[0]
	m.Caps.Images = false
	s.ex.Models.Edit(m)
	v, _ := s.ex.Models.Add(custommodel.Model{Name: "看图的", Provider: custommodel.DeepSeek, BaseURL: f.base, Model: "vision-1", Caps: custommodel.Caps{Images: true}})
	st, _ = s.ex.Models.Load()
	s.ex.Models.SetTiers(st.Default, v.ID, st.Fast, st.Balanced, st.Max)
	img := filepath.Join(s.data, "shot.png")
	writePNG(t, img, 8)
	req := s.req("看图")
	req.Images = []string{img}
	res, err := s.ex.Run(context.Background(), req, executor.Callbacks{})
	if err != nil || res.Outcome != executor.Succeeded || !strings.Contains(res.Reply, "已由「看图的」把图片转成文字") {
		t.Fatalf("%+v %v", res, err)
	}
	var main map[string]any
	for _, b := range f.requests() {
		if b["model"] == "text-1" {
			main = b
		}
	}
	user := messages(main)[1]["content"].(string)
	if !strings.Contains(user, "按钮写着「登录」") || strings.Contains(fmt.Sprint(main), "image_url") {
		t.Fatalf("the text model got %q", user)
	}
}

// fetch_url asks Policy first (a tool of its own), then reads the page as
// text; declined, nothing is read.
func TestFetchURL(t *testing.T) {
	var page *fake
	page = newFake(t, func(n int, body map[string]any) (int, string) {
		if n == 0 {
			return 200, toolCall("c1", "fetch_url", map[string]any{"url": strings.TrimSuffix(page.base, "/v1") + "/doc"})
		}
		return 200, final("读完了")
	})
	srv := testports.Listen(t)
	hs := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		io.WriteString(w, `<html><head><script>var secret=1</script><style>p{}</style></head><body><h1>合成文档</h1><p>第一段 &amp; 第二段</p></body></html>`)
	})}
	go hs.Serve(srv)
	t.Cleanup(func() { hs.Close() })
	_ = srv
	s := newSetup(t, page, "DeepSeek", "deepseek-flash")
	// The page is served by the fake's own host: point the call there.
	page.reply = func(n int, body map[string]any) (int, string) {
		if ms := messages(body); ms[len(ms)-1]["role"] == "user" {
			return 200, toolCall("c1", "fetch_url", map[string]any{"url": "http://" + srv.Addr().String() + "/doc"})
		}
		return 200, final("读完了")
	}
	var j judged
	s.ex.Run(context.Background(), s.req("读网页"), j.cb(nil))
	got := messages(page.requests()[1])[3]["content"].(string)
	if !strings.Contains(got, "合成文档") || !strings.Contains(got, "第一段 & 第二段") || strings.Contains(got, "secret") || strings.Contains(got, "<p>") {
		t.Fatalf("page text %q", got)
	}
	if len(j.reqs) != 1 || j.reqs[0].Action.Kind != policy.KindTool || !strings.HasPrefix(j.reqs[0].Action.RawTool, "fetch_url http://") {
		t.Fatalf("judged %+v", j.reqs)
	}
	// Declined: not read.
	n := len(page.requests())
	s.ex.Run(context.Background(), s.req("再读"), j.cb(func(executor.ActionRequest) executor.Judgement {
		return executor.Judgement{Verdict: executor.Decline, Message: "主人没同意。"}
	}))
	if got := messages(page.requests()[n+1])[len(messages(page.requests()[n+1]))-1]["content"].(string); got != "没执行：主人没同意。" {
		t.Fatalf("declined: %q", got)
	}
}
