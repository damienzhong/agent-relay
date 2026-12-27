package custommodel

import (
	"context"
	"io"
	"net/http"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/secret"
	"agentrelay/internal/testports"
)

// A model is shown as not working only after two checks in a row failed;
// the balance is read at most every 10 minutes unless forced.
func TestMonitor(t *testing.T) {
	var down atomic.Bool
	var balances atomic.Int32
	base := serve(t, func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/models":
			io.WriteString(w, `{"data":[{"id":"deepseek-flash"}]}`)
		case "/user/balance":
			balances.Add(1)
			io.WriteString(w, `{"is_available":true,"balance_infos":[{"currency":"CNY","total_balance":"110.00"}]}`)
		}
	})
	dir := t.TempDir()
	s := NewStore(dir, secret.NewFile(filepath.Join(dir, "s")))
	m, _ := s.Add(Model{Name: "DeepSeek 主力", Provider: DeepSeek, BaseURL: base, Model: "deepseek-flash"})
	s.SetKey(m, "sk-synthetic")
	local, _ := s.Add(Model{Name: "本机 Qwen", Provider: Local, BaseURL: "http://" + testports.Closed(t) + "/v1", Model: "qwen"})
	_ = local
	s.Add(Model{Name: "没配完", Provider: Custom, BaseURL: "https://api.example.invalid/v1", Model: "x"})
	now := time.Unix(1000, 0)
	mo := &Monitor{Store: s, Now: func() time.Time { return now }}
	ctx := context.Background()

	mo.Check(ctx, false)
	st := mo.States()
	if st[0].Text() != "余额 ¥110.00" || st[2].Text() != "没配完整：没填接口地址或 API key" {
		t.Fatalf("first check: %q %q %q", st[0].Text(), st[1].Text(), st[2].Text())
	}
	if st[1].Text() != "能用" { // one failure is not shown
		t.Fatalf("local after one failure: %q", st[1].Text())
	}
	mo.Check(ctx, false)
	if got := mo.States()[1].Text(); got != "连不上：本机的模型服务没开" {
		t.Fatalf("local after two failures: %q", got)
	}
	if balances.Load() != 1 {
		t.Fatalf("balance read %d times within 10 minutes", balances.Load())
	}
	now = now.Add(BalanceEvery)
	mo.Check(ctx, false)
	mo.Check(ctx, true)
	if balances.Load() != 3 {
		t.Fatalf("balance read %d times", balances.Load())
	}
	down.Store(true)
	mo.Check(ctx, false)
	if got := mo.States()[0].Text(); got != "余额 ¥110.00" {
		t.Fatalf("after one 401: %q", got)
	}
	mo.Check(ctx, false)
	if got := mo.States()[0].Text(); got != "API key 不对或已失效" {
		t.Fatalf("after two 401s: %q", got)
	}
	if b, ok := mo.Balance(); !ok || b.Text() != "DeepSeek 余额 ¥110.00" {
		t.Fatalf("Balance %v %v", b, ok)
	}
}
