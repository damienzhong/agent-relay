package teamrun

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/team"
)

// resultCards runs one commit acceptance whose reviewer writes report(w) and
// returns the phone cards the runner made of it.
func resultCards(t *testing.T, report func(w *team.Work) string) []team.Card {
	t.Helper()
	f := newFx(t, team.Member{})
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "export.go", Mode: 0o644, Size: 7, Typeflag: tar.TypeReg})
	tw.Write([]byte("package"))
	tw.Close()
	f.env.Export = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(b.Bytes()); return err }
	var mu sync.Mutex
	var cards []team.Card
	f.r.cfg.Result = func(_ context.Context, c team.Card) {
		mu.Lock()
		cards = append(cards, c)
		mu.Unlock()
	}
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(w.Report, []byte(report(w)), 0o600)
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000c1", Credits: 1.5}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id, _, err := team.CreateCommit(f.ctx, f.db, f.env, team.CommitIntake{TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, MemberID: f.qa.ID,
		Commit: pickCommit, Branch: "feature/export", Goal: "检查中文列名", Request: rid(), Subject: "导出报表时保留中文列名"})
	if err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	f.wait(id, "pending")
	mu.Lock()
	defer mu.Unlock()
	return append([]team.Card(nil), cards...)
}

// The phone card of an accepted report is green only for a clean pass; a
// 退回 conclusion, a failed check, a report without evidence or with an
// empty table and a 需要产品决策 are not (the console's headline follows the
// same rule).
func TestResultCardLevels(t *testing.T) {
	table := func(rows ...string) string {
		return "\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n" + strings.Join(rows, "\n") + "\n"
	}
	pass := "| 中文列名 | 实测通过 | 6 列一致 |"
	for _, c := range []struct {
		name, verdict, rest string
		level               int
		gaps                bool
	}{
		{"clean pass", "通过", table(pass), team.LevelOK, false},
		{"pass with a gap", "通过", table(pass, "| Excel | 未验证 | 缺少 Excel |"), team.LevelCaution, true},
		{"pass with a failure", "通过", table(pass, "| 空数据 | 失败 | 抛异常 |"), team.LevelProblem, false},
		{"pass without a table", "通过", "\n没有表。\n", team.LevelCaution, false},
		{"pass with an empty table", "通过", table(), team.LevelCaution, false},
		{"sent back, all passed", "退回", table(pass), team.LevelProblem, false},
		{"product decision, all passed", "需要产品决策", table(pass), team.LevelCaution, false},
		// 复核 1: a failure past the first 50 rows, in a second table, or
		// in a row that only looks like the package's sample.
		{"row 51 failed", "通过", table(append(rows(50, pass), "| 第 51 项 | 失败 | 抛异常 |")...), team.LevelProblem, false},
		{"51 rows passed", "通过", table(rows(51, pass)...), team.LevelCaution, false},
		{"two tables, the second failed", "通过", table(pass) + table("| 空数据 | 失败 | 抛异常 |"), team.LevelProblem, false},
		{"a sample-like row failed", "通过", table(pass, "| 一项检查 | 失败 | 做了什么、看到了什么：导出失败 |"), team.LevelProblem, false},
	} {
		cards := resultCards(t, func(w *team.Work) string { return header(w, c.verdict) + c.rest })
		if len(cards) != 1 || cards[0].Level != c.level || cards[0].Gaps != c.gaps {
			t.Errorf("%s: cards %+v, want level %d gaps %v", c.name, cards, c.level, c.gaps)
		}
		// The lines the runner adds are on the card with and without buttons.
		if len(cards) == 1 {
			body, plain := cards[0].Body, cards[0].Plain
			i, j := strings.Index(body, "\n**到哪里找**"), strings.Index(plain, "\n**到哪里找**")
			if i < 0 || j < 0 || body[i:] != plain[j:] {
				t.Errorf("%s: body %q plain %q", c.name, body, plain)
			}
		}
	}
}

// rows is n copies of row.
func rows(n int, row string) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = row
	}
	return out
}
