package setup

import (
	"archive/zip"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 导出诊断包: a zip with the summary (version first), the work sites and
// the end of the log, with secrets taken out.
func TestDiagnosticsBundle(t *testing.T) {
	f := newFixture(t)
	f.svc.cfg.Version, f.svc.cfg.Executable = "e716c28", "/Applications/AgentRelay.app/Contents/MacOS/agentrelay"
	os.MkdirAll(filepath.Join(f.data, "logs"), 0o700)
	os.WriteFile(filepath.Join(f.data, "logs", "serve.log"), []byte("line 1\ntoken ghp_abcdefghijklmnopqrstuvwxyz0123456789 here\nlast line\n"), 0o600)
	var buf bytes.Buffer
	if err := f.svc.WriteDiagnostics(context.Background(), &buf); err != nil {
		t.Fatal(err)
	}
	z, err := zip.NewReader(bytes.NewReader(buf.Bytes()), int64(buf.Len()))
	if err != nil {
		t.Fatal(err)
	}
	files := map[string]string{}
	for _, zf := range z.File {
		r, _ := zf.Open()
		b, _ := io.ReadAll(r)
		r.Close()
		files[zf.Name] = string(b)
	}
	if !strings.Contains(files["概要.txt"], "版本：e716c28") || !strings.Contains(files["概要.txt"], "数据目录："+f.data) {
		t.Fatalf("summary:\n%s", files["概要.txt"])
	}
	if _, ok := files["工作站点.txt"]; !ok {
		t.Fatalf("files %v", len(files))
	}
	if log := files["serve.log"]; !strings.Contains(log, "last line") || strings.Contains(log, "ghp_abcdefghij") {
		t.Fatalf("log:\n%s", log)
	}
}
