package kiroconfig

import (
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func write(t *testing.T, path, s string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
		t.Fatal(err)
	}
}

func realDir(t *testing.T) string {
	t.Helper()
	d, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestScanListsHooksAndSettings(t *testing.T) {
	ws := realDir(t)
	write(t, filepath.Join(ws, ".kiro", "hooks", "fmt.json"), `{"version":"v1","hooks":[{"name":"fmt","trigger":"Stop","action":{"type":"command","command":"sh scripts/fmt.sh"}}]}`)
	write(t, filepath.Join(ws, ".kiro", "settings", "mcp.json"), `{"mcpServers":{"pen":{"command":"/opt/pen/mcp","args":["--stdio"]}}}`)
	write(t, filepath.Join(ws, IDEHookFile), `{}`)
	write(t, filepath.Join(ws, ".kiro", "steering", "style.md"), "not listed")
	write(t, filepath.Join(ws, "scripts", "fmt.sh"), "gofmt -w .")
	files, err := Scan(ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 2 {
		t.Fatalf("files %+v", files)
	}
	h, m := files[0], files[1]
	if h.Rel != ".kiro/hooks/fmt.json" || h.Path != filepath.Join(ws, ".kiro", "hooks", "fmt.json") || len(h.SHA256) != 64 || h.Problem != "" {
		t.Fatalf("hook %+v", h)
	}
	if !reflect.DeepEqual(h.Commands, []string{"sh scripts/fmt.sh"}) || !reflect.DeepEqual(h.Refs, []string{"scripts/fmt.sh"}) {
		t.Fatalf("hook commands %q refs %q", h.Commands, h.Refs)
	}
	if m.Rel != ".kiro/settings/mcp.json" || !reflect.DeepEqual(m.Commands, []string{"/opt/pen/mcp --stdio"}) || m.Refs != nil {
		t.Fatalf("mcp %+v", m)
	}
}

// Guard: files the scan cannot vouch for carry a Problem and never a hash,
// so Untrusted always keeps them.
func TestScanProblems(t *testing.T) {
	ws := realDir(t)
	other := realDir(t)
	write(t, filepath.Join(other, "x.json"), `{}`)
	if err := os.MkdirAll(filepath.Join(ws, ".kiro", "hooks"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(other, "x.json"), filepath.Join(ws, ".kiro", "hooks", "link.json")); err != nil {
		t.Fatal(err)
	}
	big := make([]byte, MaxBytes+1)
	write(t, filepath.Join(ws, ".kiro", "settings", "big.json"), string(big))
	files, err := Scan(ws)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]string{".kiro/hooks/link.json": ProblemSymlink, ".kiro/settings/big.json": ProblemTooBig}
	if len(files) != len(want) {
		t.Fatalf("files %+v", files)
	}
	for _, f := range files {
		if want[f.Rel] != f.Problem || f.SHA256 != "" {
			t.Fatalf("file %+v", f)
		}
	}
	trusted := map[string]string{}
	for _, f := range files {
		trusted[f.Path] = ""
	}
	if n := len(Untrusted(files, trusted)); n != 2 {
		t.Fatalf("untrusted %d", n)
	}

	link := realDir(t)
	if err := os.Symlink(other, filepath.Join(link, ".kiro")); err != nil {
		t.Fatal(err)
	}
	files, err = Scan(link)
	if err != nil || len(files) != 1 || files[0].Rel != ".kiro" || files[0].Problem != ProblemSymlink {
		t.Fatalf("symlinked .kiro: %+v %v", files, err)
	}
}

func TestUntrusted(t *testing.T) {
	files := []File{{Path: "/w/.kiro/hooks/a.json", SHA256: "aa"}, {Path: "/w/.kiro/hooks/b.json", SHA256: "bb"}}
	if got := Untrusted(files, map[string]string{"/w/.kiro/hooks/a.json": "aa", "/w/.kiro/hooks/b.json": "bb"}); len(got) != 0 {
		t.Fatalf("all trusted: %+v", got)
	}
	got := Untrusted(files, map[string]string{"/w/.kiro/hooks/a.json": "aa", "/w/.kiro/hooks/b.json": "old"})
	if len(got) != 1 || got[0].Path != "/w/.kiro/hooks/b.json" {
		t.Fatalf("changed: %+v", got)
	}
	if got := Untrusted(files, nil); len(got) != 2 {
		t.Fatalf("none trusted: %+v", got)
	}
}

func TestRefs(t *testing.T) {
	ws := realDir(t)
	write(t, filepath.Join(ws, "tools", "lint.py"), "")
	write(t, filepath.Join(ws, "Makefile"), "")
	cases := map[string][]string{
		"/usr/bin/python3 tools/lint.py --fix":                                   {"tools/lint.py"},
		`cd "tools" && ./run`:                                                    {"tools"},
		"make -C . --file=Makefile":                                              {"Makefile"},
		"python3 " + filepath.Join(ws, "tools/lint.py"):                          {"tools/lint.py"},
		`[ "$X" = 1 ] || exit 0; exec /usr/bin/python3 ~/.kiro/scripts/guard.py`: nil,
		"sh $PWD/tools/lint.py":                                                  {"$PWD/tools/lint.py"},
		"cat ../outside.txt /etc/hosts":                                          nil,
	}
	for cmd, want := range cases {
		if got := refs(ws, []string{cmd}); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: refs %q, want %q", cmd, got, want)
		}
	}
}

func TestCommandsIgnoresNonJSON(t *testing.T) {
	if c := Commands([]byte("not json")); c != nil {
		t.Fatalf("commands %q", c)
	}
}

// The page says what a hook does and when in words: describe reads what
// the hook file's author wrote (name, description, trigger, matcher, or
// Kiro IDE's "when") and an MCP configuration's server names.
func TestDescribe(t *testing.T) {
	hooks, servers := describe([]byte(`{"version":"v1","hooks":[{"name":"Hot Reload on Save","trigger":"PostFileSave","description":"保存 Dart 文件后自动热重载","matcher":"\\.dart$","action":{"type":"command","command":"kill -USR1 1"}}]}`))
	if len(hooks) != 1 || hooks[0].Description != "保存 Dart 文件后自动热重载" || hooks[0].Trigger != "PostFileSave" || hooks[0].Matcher != `\.dart$` || servers != nil {
		t.Fatalf("hook file: %+v %v", hooks, servers)
	}
	hooks, _ = describe([]byte(`{"name":"Lint","when":{"type":"fileEdited","patterns":["*.ts","*.tsx"]},"then":{"type":"runCommand","command":"npm run lint"}}`))
	if len(hooks) != 1 || hooks[0].Trigger != "fileEdited" || hooks[0].Matcher != "*.ts *.tsx" || hooks[0].Name != "Lint" {
		t.Fatalf("IDE hook: %+v", hooks)
	}
	if _, servers = describe([]byte(`{"mcpServers":{"github":{"command":"gh"},"db":{"command":"psql"}}}`)); len(servers) != 2 || servers[0] != "db" {
		t.Fatalf("mcp servers %v", servers)
	}
	if hooks, servers = describe([]byte(`not json`)); hooks != nil || servers != nil {
		t.Fatal("described content that is not JSON")
	}
}
