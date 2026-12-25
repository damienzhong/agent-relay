package setup

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/evolve"
)

// shotGUI is a window process that can take a screenshot.
type shotGUI struct {
	*fakeGUI
	cancel bool
	path   string
}

func (g *shotGUI) Screenshot(_ context.Context, path string) error {
	g.path = path
	if g.cancel {
		return ErrCancelled
	}
	return os.WriteFile(path, []byte("\x89PNG fake"), 0o600)
}

// 截屏：窗口进程拖框截图，图回到页面，临时文件删掉；按 esc 是取消；没有窗口进程时
// 说清楚。顶栏知道能不能截屏。
func TestConsoleScreenshot(t *testing.T) {
	var g *shotGUI
	f := newFixture(t, func(f *fixture) { g = &shotGUI{fakeGUI: f.gui}; f.cfg.GUI = g })
	p := newPage(t, f)
	p.open()
	resp, b := p.do(http.MethodPost, shotAPI, map[string]any{})
	var v ShotView
	if resp.StatusCode != http.StatusOK || json.Unmarshal(b, &v) != nil || !strings.HasPrefix(v.Name, "截图-") || !strings.HasSuffix(v.Name, ".png") {
		t.Fatalf("%d %s", resp.StatusCode, b)
	}
	if raw, _ := base64.StdEncoding.DecodeString(v.Data); string(raw) != "\x89PNG fake" {
		t.Fatalf("data %q", raw)
	}
	if !strings.HasPrefix(g.path, filepath.Join(f.data, "incoming", "shots")) {
		t.Fatalf("path %s", g.path)
	}
	if _, err := os.Stat(g.path); !os.IsNotExist(err) {
		t.Fatal("the screenshot was left on disk")
	}
	g.cancel = true
	resp, b = p.do(http.MethodPost, shotAPI, map[string]any{})
	if resp.StatusCode != http.StatusOK || !strings.Contains(string(b), `"cancelled":true`) {
		t.Fatalf("cancel: %d %s", resp.StatusCode, b)
	}
	if resp, _ = p.do(http.MethodGet, shotAPI, nil); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Fatalf("GET %d", resp.StatusCode)
	}
	cv, _ := f.svc.Console(context.Background())
	if !cv.Shot {
		t.Fatal("shot not offered")
	}

	f2 := newFixture(t)
	p2 := newPage(t, f2)
	p2.open()
	resp, b = p2.do(http.MethodPost, shotAPI, map[string]any{})
	if resp.StatusCode != http.StatusBadRequest || !strings.Contains(string(b), "⌘⇧4") {
		t.Fatalf("no window process: %d %s", resp.StatusCode, b)
	}
	if cv, _ := f2.svc.Console(context.Background()); cv.Shot {
		t.Fatal("shot offered without a window process")
	}
}

// 顶栏的下一代提醒：评测过了说可以升级，试用中说剩几小时，满一天说可以全部换；装上
// 以后、没有下一代时不说。
func TestConsoleEvoBar(t *testing.T) {
	f := newFixture(t, func(f *fixture) {
		f.cfg.Version = "aaaaaaa"
		f.cfg.Evolve = &evolve.Service{DB: f.db, DataDir: f.data, Version: "aaaaaaa", Now: f.clock.Now, Alive: func(int) bool { return true }}
	})
	ctx := context.Background()
	bar := func() *EvoBar {
		v, err := f.svc.Console(ctx)
		if err != nil {
			t.Fatal(err)
		}
		return v.Evo
	}
	if b := bar(); b != nil {
		t.Fatalf("nothing yet %+v", b)
	}
	now := f.clock.Now().UnixMilli()
	f.db.Exec("INSERT INTO evo_candidate(from_ver,version,state,app,started_at) VALUES('aaaaaaa','bbbbbbb','regressed','/x',?)", now)
	if b := bar(); b != nil {
		t.Fatalf("regressed %+v", b)
	}
	f.db.Exec("UPDATE evo_candidate SET state='passed'")
	if b := bar(); b == nil || b.Kind != "up" || b.Text != "下一代可以升级了" {
		t.Fatalf("passed %+v", b)
	}
	f.db.Exec("INSERT INTO ai_team(id,name,project,handoff,revision) VALUES(2,'AgentRelay 产品研发团队','/x','/y',1)")
	f.db.Exec("INSERT INTO evo_pilot(candidate_id,team_id,from_ver,version,state,pid,started_at,ends_at) VALUES(1,2,'aaaaaaa','bbbbbbb','running',7,?,?)", now, now+int64(14*time.Hour/time.Millisecond)+60000)
	if b := bar(); b == nil || b.Kind != "trial" || b.Hours != 14 || !strings.Contains(b.Text, "剩 14 小时") {
		t.Fatalf("trial %+v", b)
	}
	f.db.Exec("UPDATE evo_pilot SET ends_at=?", now-1)
	if b := bar(); b == nil || b.Kind != "switch" {
		t.Fatalf("day over %+v", b)
	}
	f.db.Exec("UPDATE evo_pilot SET state='switched'")
	f.db.Exec("UPDATE evo_candidate SET version='aaaaaaa'")
	if b := bar(); b != nil {
		t.Fatalf("installed %+v", b)
	}
}
