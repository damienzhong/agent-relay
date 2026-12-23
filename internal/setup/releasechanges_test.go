package setup

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

// 查看新增改动 (P3): the commits and files from the assessed base to the
// main branch's new HEAD, from the local git; a commit not in the local
// repository is said so (no fetch); only full commit ids are taken.
func TestReleaseChanges(t *testing.T) {
	f, _, project, _ := verifyFixture(t)
	os.WriteFile(filepath.Join(project, "app.go"), []byte("package app\n"), 0o600)
	gitIn(t, f.home, project, "init", "-q")
	gitIn(t, f.home, project, "add", "app.go")
	gitIn(t, f.home, project, "commit", "-q", "-m", "基础版")
	base := gitIn(t, f.home, project, "rev-parse", "HEAD")
	os.WriteFile(filepath.Join(project, "perm.go"), []byte("package app\n"), 0o600)
	gitIn(t, f.home, project, "add", "perm.go")
	gitIn(t, f.home, project, "commit", "-q", "-m", "成员权限改为默认只读")
	head := gitIn(t, f.home, project, "rev-parse", "HEAD")
	ctx := context.Background()
	tr := teamRow{Project: project}
	v, err := f.svc.releaseChanges(ctx, tr, team.Moved{From: base, To: head})
	m := v.(map[string]any)
	if err != nil || m["problem"] != nil || len(m["commits"].([]string)) != 1 || !strings.Contains(m["commits"].([]string)[0], "成员权限改为默认只读") ||
		strings.Join(m["files"].([]string), ",") != "A\tperm.go" {
		t.Fatalf("changes %+v %v", m, err)
	}
	v, _ = f.svc.releaseChanges(ctx, tr, team.Moved{From: base, To: strings.Repeat("d", 40)})
	if p, _ := v.(map[string]any)["problem"].(string); !strings.Contains(p, "本机仓库里还没有提交 ddddddd") {
		t.Fatalf("missing commit %+v", v)
	}
	if _, err := f.svc.releaseChanges(ctx, tr, team.Moved{From: base, To: "HEAD; rm -rf /"}); err == nil {
		t.Fatal("a non-commit taken")
	}
}
