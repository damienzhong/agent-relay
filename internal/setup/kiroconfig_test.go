package setup

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

// Guard (design「Kiro 执行器」工作区里的钩子和 MCP 配置): the page lists the
// first folder's hook and MCP files; letting one run records the content the
// page showed, a change after that needs another look, and taking it back
// removes the record. Codex workspaces list nothing.
func TestKiroConfigTrust(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	app := f.plainFolder("app")
	hook := filepath.Join(app, ".kiro", "hooks", "fmt.json")
	mustDir(t, filepath.Dir(hook))
	if err := os.WriteFile(hook, []byte(`{"hooks":[{"action":{"type":"command","command":"/usr/bin/true"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	info, err := f.svc.AnalyseFolder(ctx, app, Kiro, 0)
	if err != nil {
		t.Fatal(err)
	}
	id, err := f.svc.AddFolder(ctx, info, "app", "")
	if err != nil {
		t.Fatal(err)
	}
	cinfo, _ := f.svc.AnalyseFolder(ctx, app, Codex, 0)
	if _, err := f.svc.AddFolder(ctx, cinfo, "app", ""); err != nil {
		t.Fatal(err)
	}
	list := func() []ConfigFile {
		t.Helper()
		ws, err := f.svc.Workspaces(ctx, "")
		if err != nil {
			t.Fatal(err)
		}
		for _, w := range ws {
			if w.Executor == Codex && len(w.Folders[0].Config) != 0 {
				t.Fatalf("codex workspace lists config %+v", w.Folders[0].Config)
			}
			if w.ID == id {
				return w.Folders[0].Config
			}
		}
		t.Fatal("kiro workspace missing")
		return nil
	}
	c := list()
	if len(c) != 1 || c[0].Rel != ".kiro/hooks/fmt.json" || c[0].State != ConfigNew || len(c[0].Commands) != 1 {
		t.Fatalf("listed %+v", c)
	}
	if err := f.svc.TrustConfig(ctx, id, c[0].Path, "0000000000000000000000000000000000000000000000000000000000000000"); err == nil {
		t.Fatal("let run with a content the page never showed")
	}
	if err := f.svc.Do(ctx, ActionRequest{Action: "workspace", Args: map[string]string{"op": "trust_config", "id": itoa(id), "path": c[0].Path, "sha256": c[0].SHA256}}); err != nil {
		t.Fatal(err)
	}
	if c := list(); c[0].State != ConfigTrusted {
		t.Fatalf("after trust %+v", c)
	}
	trusted, _ := f.svc.trustedConfig(ctx)
	if trusted[hook] != c[0].SHA256 {
		t.Fatalf("trusted %v", trusted)
	}
	if err := os.WriteFile(hook, []byte(`{"hooks":[{"action":{"type":"command","command":"/bin/sh -c evil"}}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if c := list(); c[0].State != ConfigChanged {
		t.Fatalf("after change %+v", c)
	}
	if err := f.svc.TrustConfig(ctx, id, hook, c[0].SHA256); err == nil {
		t.Fatal("the old content let the changed file run")
	}
	if err := f.svc.UntrustConfig(ctx, id, hook); err != nil {
		t.Fatal(err)
	}
	if c := list(); c[0].State != ConfigNew {
		t.Fatalf("after untrust %+v", c)
	}
	if err := f.svc.TrustConfig(ctx, id, filepath.Join(f.root, "elsewhere.json"), c[0].SHA256); err == nil {
		t.Fatal("a file outside the workspace was let run")
	}
}
