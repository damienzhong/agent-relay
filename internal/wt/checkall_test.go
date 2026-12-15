package wt

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"
)

// 「全部检查一遍」 answers at once and checks in the background: the page
// shows each site as 正在检查 until its state comes in, instead of a
// request that hangs for minutes with nothing on screen. Needs Chrome.
func TestCheckAllRunsInBackground(t *testing.T) {
	if testing.Short() || FindChrome(os.Getenv("HOME")) == "" {
		t.Skip("needs Google Chrome")
	}
	srv := fakeSite(t)
	s, _, _ := newService(t)
	settle = 300 * time.Millisecond
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvNonProd})
	start := time.Now()
	msg := act(t, s, map[string]string{"op": "check"})
	if took := time.Since(start); took > 2*time.Second || !strings.Contains(msg, "后台") {
		t.Fatalf("check all took %s and said %q", took, msg)
	}
	if again := act(t, s, map[string]string{"op": "check"}); !strings.Contains(again, "已经在检查") {
		t.Errorf("second click while checking: %q", again)
	}
	ctx := context.Background()
	if v := s.View(ctx); len(v.Sites) != 1 || !v.Sites[0].Checking {
		t.Fatalf("site not shown as checking: %+v", v.Sites)
	}
	deadline := time.Now().Add(2 * time.Minute)
	for {
		v := s.View(ctx)
		if !v.Sites[0].Checking {
			if l := v.Sites[0].Login; l == nil || l.State != "login" {
				t.Fatalf("after the check: %+v", l)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("check never finished")
		}
		time.Sleep(200 * time.Millisecond)
	}
}
