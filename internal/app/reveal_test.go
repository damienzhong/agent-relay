package app

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fakeResources(t *testing.T) string {
	t.Helper()
	res := t.TempDir()
	for name, body := range map[string]string{
		"assets/agentrelay-240.png":            "icon",
		"assets/agentrelay-preview.png":        "preview",
		"assets/dingtalk/agentrelay-card.json": `{"card":1}`,
		"assets/dingtalk/agentrelay-card.md":   "notes",
	} {
		p := filepath.Join(res, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return res
}

// The icon, the preview and the card template are copied out of the app, so
// the file chooser of a web page can reach them: each under its own name, in
// one folder, readable like a download.
func TestStageAssetsCopiesFilesOutOfTheApp(t *testing.T) {
	res := fakeResources(t)
	dest := filepath.Join(t.TempDir(), "Downloads", assetsFolder)
	rels := []string{"assets/agentrelay-240.png", "assets/agentrelay-preview.png", "assets/dingtalk/agentrelay-card.json", "assets/dingtalk/agentrelay-card.md"}
	got, err := stageAssets(res, dest, rels)
	if err != nil || len(got) != 4 {
		t.Fatalf("stageAssets = %v, %v", got, err)
	}
	for i, want := range []string{"agentrelay-240.png", "agentrelay-preview.png", "agentrelay-card.json", "agentrelay-card.md"} {
		if filepath.Base(got[i]) != want || filepath.Dir(got[i]) != dest {
			t.Errorf("copy %d is %s; want %s in %s", i, got[i], want, dest)
		}
		if fi, err := os.Stat(got[i]); err != nil || fi.Mode().Perm() != 0o644 {
			t.Errorf("%s: %v %v", got[i], fi, err)
		}
	}
	if b, _ := os.ReadFile(got[2]); string(b) != `{"card":1}` {
		t.Errorf("the template copy is %q", b)
	}
	// Again (the owner clicks twice): same files, no error, no stray temp files.
	if _, err := stageAssets(res, dest, rels); err != nil {
		t.Fatalf("second time: %v", err)
	}
	ents, _ := os.ReadDir(dest)
	if len(ents) != 4 {
		t.Errorf("the folder has %d entries after two clicks, want 4", len(ents))
	}
}

// Only files below the resources: a path that climbs out or is absolute is
// refused, and nothing is copied for it.
func TestStageAssetsStaysInsideTheResources(t *testing.T) {
	res := fakeResources(t)
	secret := filepath.Join(filepath.Dir(res), "outside.txt")
	os.WriteFile(secret, []byte("no"), 0o600)
	for _, bad := range []string{"../outside.txt", "assets/../../outside.txt", secret} {
		dest := filepath.Join(t.TempDir(), "d")
		if got, err := stageAssets(res, dest, []string{bad}); err == nil || len(got) != 0 {
			t.Errorf("%q was copied: %v, %v", bad, got, err)
		} else if !strings.Contains(err.Error(), "outside the resources") {
			t.Errorf("%q: %v", bad, err)
		}
		if ents, _ := os.ReadDir(dest); len(ents) != 0 {
			t.Errorf("%q left files in the folder: %v", bad, ents)
		}
	}
}

// A missing file is an error, not an empty success.
func TestStageAssetsReportsAMissingFile(t *testing.T) {
	res := fakeResources(t)
	if _, err := stageAssets(res, filepath.Join(t.TempDir(), "d"), []string{"assets/nope.png"}); err == nil {
		t.Fatal("a file that is not there was copied")
	}
}
