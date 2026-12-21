package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func realTemp(t *testing.T) string {
	t.Helper()
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return root
}

func mkdirs(t *testing.T, dirs ...string) {
	t.Helper()
	for _, d := range dirs {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
}

func TestHandoffProblem(t *testing.T) {
	root := realTemp(t)
	home := filepath.Join(root, "home")
	project := filepath.Join(home, "workspace", "app")
	data := filepath.Join(root, "data")
	beside := filepath.Join(home, "workspace", ".kiro-out", "app-handoff")
	mkdirs(t, project, data, beside, filepath.Join(project, "docs"), filepath.Join(home, ".ssh", "x"), filepath.Join(home, "Library", "x"),
		filepath.Join(home, ".kiro", "x"), filepath.Join(data, "tasks"))
	if err := os.Symlink(beside, filepath.Join(root, "alias")); err != nil {
		t.Fatal(err)
	}
	p := Places{Home: home, Project: project, Data: data}
	if got := HandoffProblem(beside, p); got != "" {
		t.Fatalf("beside the project refused: %s", got)
	}
	for _, bad := range []string{"", "relative", project, filepath.Join(project, "docs"), filepath.Join(home, "workspace"), home, root,
		filepath.Join(home, ".ssh", "x"), filepath.Join(home, "Library", "x"), filepath.Join(home, ".kiro", "x"), data, filepath.Join(data, "tasks"),
		filepath.Join(root, "alias"), filepath.Join(root, "missing"), beside + "/../app-handoff",
		"/", "/etc", "/private/etc/ssh", "/usr/local", "/System", "/SYSTEM/Library", "/Library/Preferences", "/bin", "/Applications", "/private/var/db", "/tmp", "/private/tmp"} {
		if HandoffProblem(bad, p) == "" {
			t.Errorf("accepted %q", bad)
		}
	}
	// Whole path components: a folder named like a system root is fine.
	for _, ok := range []string{"/usr-project", "/LibraryDocs"} {
		low := strings.ToLower(ok)
		for _, s := range systemTrees {
			if foldUnder(s, low) {
				t.Errorf("%s matched %s", ok, s)
			}
		}
	}
}

func TestReadFileAndPublish(t *testing.T) {
	root := realTemp(t)
	dir := filepath.Join(root, "handoff")
	outside := filepath.Join(root, "outside.md")
	mkdirs(t, filepath.Join(dir, "v6"))
	write := func(path, s string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(dir, "v6", "handoff.md"), "# 送验单\n")
	write(outside, "secret")
	write(filepath.Join(dir, "big.md"), strings.Repeat("x", MaxInput+1))
	write(filepath.Join(dir, "bin.sh"), "echo")
	if err := os.Symlink(outside, filepath.Join(dir, "link.md")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(root, filepath.Join(dir, "up")); err != nil {
		t.Fatal(err)
	}
	if err := os.Link(outside, filepath.Join(dir, "hard.md")); err != nil {
		t.Fatal(err)
	}
	rel, b, sum, err := ReadFile(dir, filepath.Join(dir, "v6", "handoff.md"))
	if err != nil || rel != "v6/handoff.md" || string(b) != "# 送验单\n" || len(sum) != 64 {
		t.Fatalf("read %q %q %v", rel, b, err)
	}
	for _, bad := range []string{"", "../outside.md", outside, "link.md", "up/outside.md", "hard.md", "big.md", "bin.sh", "v6", "missing.md", "v6/../../outside.md"} {
		if _, _, _, err := ReadFile(dir, bad); err == nil {
			t.Errorf("read %q", bad)
		}
	}
	sum1, again, err := Publish(dir, "agentrelay/T-1/r1/package.md", []byte("pkg"))
	if err != nil || again {
		t.Fatal(err)
	}
	if sum2, again, err := Publish(dir, "agentrelay/T-1/r1/package.md", []byte("pkg")); err != nil || !again || sum2 != sum1 {
		t.Fatalf("republish %v %v", again, err)
	}
	if _, _, err := Publish(dir, "agentrelay/T-1/r1/package.md", []byte("changed")); err == nil {
		t.Fatal("replaced a published file")
	}
	if _, _, err := Publish(dir, "up/escape.md", []byte("x")); err == nil {
		t.Fatal("wrote through a link")
	}
	if _, err := os.Stat(filepath.Join(root, "escape.md")); !os.IsNotExist(err) {
		t.Fatal("escaped the folder")
	}
	if _, _, err := Publish(dir, "../escape.md", []byte("x")); err == nil {
		t.Fatal("wrote outside")
	}
	entries, _ := os.ReadDir(filepath.Join(dir, "agentrelay/T-1/r1"))
	if len(entries) != 1 {
		t.Fatalf("temporary files left: %v", entries)
	}
	if fi, _ := os.Stat(filepath.Join(dir, "agentrelay/T-1/r1/package.md")); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestParseNote(t *testing.T) {
	n := ParseNote(`# 账本 06 · 查询与筛选

- PR：#1329
- Head SHA：18bd8a0c0ffee0000000000000000000000000aa
- 验收依据：已批准的设计稿 v3
- 轮次：第 1 轮

## 交付物

- 服务端筛选接口
- 自测报告

后面引用了旧版本 Head SHA: 0000000000000000000000000000000000000000
`)
	if n.Title != "账本 06 · 查询与筛选" || n.Source != "PR #1329" || n.Version != "18bd8a0c0ffee0000000000000000000000000aa" ||
		n.Basis != "已批准的设计稿 v3" || n.Round != 1 || len(n.Deliverables) != 2 || len(n.Missing) != 0 {
		t.Fatalf("%+v", n)
	}
	short := ParseNote("送验版本: 18bd8a0\n")
	if short.Version != "18bd8a0" || !strings.Contains(strings.Join(short.Missing, ","), "送验版本") || !strings.Contains(strings.Join(short.Missing, ","), "验收依据") {
		t.Fatalf("%+v", short)
	}
	table := ParseNote("| 交付物 | 接口、文档 |\n| 送验轮次 | 2 |\n| 工作项 | 报表导出 |\n")
	// One cell is one item: its 顿号 are part of it.
	if table.Round != 2 || table.Source != "报表导出" || len(table.Deliverables) != 1 || table.Deliverables[0] != "接口、文档" {
		t.Fatalf("%+v", table)
	}
}

// A bound session's folder: the project or a folder that contains it,
// never the home folder, what contains it, the root, a system folder, a
// credentials or app data place, or AgentRelay's data directory.
func TestSessionFolders(t *testing.T) {
	p := Places{Home: "/Users/you", Data: "/Users/you/Library/Application Support/AgentRelay"}
	for _, c := range []struct {
		project string
		want    []string
	}{
		{"/Users/you/workspace/agent-relay", []string{"/Users/you/workspace/agent-relay", "/Users/you/workspace"}},
		{"/Users/you/code/a/b", []string{"/Users/you/code/a/b", "/Users/you/code/a", "/Users/you/code"}},
		{"/Users/you/proj", []string{"/Users/you/proj"}},
		{"/private/tmp/root/projA", []string{"/private/tmp/root/projA", "/private/tmp/root"}},
		{"/Users/you/.kiro/x/p", []string{"/Users/you/.kiro/x/p"}},
		{"relative/p", nil},
	} {
		got := SessionFolders(c.project, p)
		if strings.Join(got, "|") != strings.Join(c.want, "|") {
			t.Errorf("%s: %v, want %v", c.project, got, c.want)
		}
	}
	for _, bad := range []string{"/", "/Users", "/Users/you", "/private/tmp", "/opt/x", "/Users/you/Library", "/Users/you/Library/Application Support/AgentRelay"} {
		if SessionFolderProblem(bad, p) == "" {
			t.Errorf("%s allowed", bad)
		}
	}
}

// An unknown home directory is a failure: it is what keeps the home folder
// and the credentials and app data places in it out of the folders a
// session may be bound on, so without it no folder that contains the
// project is one. The project itself is not such a folder.
func TestSessionFoldersWithoutHome(t *testing.T) {
	for _, p := range []Places{
		{Data: "/Users/you/Library/Application Support/AgentRelay"},
		{},
		{Home: "you", Data: "/x"},
	} {
		if got := SessionFolders("/Users/you/workspace/agent-relay", p); strings.Join(got, "|") != "/Users/you/workspace/agent-relay" {
			t.Errorf("%+v: %v", p, got)
		}
		for _, dir := range []string{"/Users/you/workspace", "/Users/you/code/a", "/private/tmp/root", "/Users/you", "/Users/you/.ssh", "/data/ws"} {
			if SessionFolderProblem(dir, p) == "" {
				t.Errorf("%+v: %s allowed", p, dir)
			}
		}
	}
}
