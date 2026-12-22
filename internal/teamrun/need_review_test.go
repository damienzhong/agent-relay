package teamrun

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/team"
)

// approvedNeed is a need whose design (one screen) the owner approved,
// before any developer dispatch: the product member's turn is the
// stand-in's, the developer's is left to the test.
func approvedNeed(t *testing.T) (*fx, int64) {
	t.Helper()
	f := newFx(t, team.Member{})
	ok := func(context.Context, *sql.Tx, string, team.Member) error { return nil }
	if _, err := team.Apply(f.ctx, f.db, team.Change{Action: "save", TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, Revision: f.team.Revision,
		Member: team.Member{Name: "产品与设计", Role: "product", Tool: "kiro", Deliverable: "设计稿", Prompt: "整理需求"}}, ok); err != nil {
		t.Fatal(err)
	}
	ts, _ := team.List(f.ctx, f.db)
	f.team = ts[0]
	var product team.Member
	for _, a := range f.team.Modules[0].Members {
		if a.Role == "product" {
			product = a
		}
	}
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	tw.WriteHeader(&tar.Header{Name: "app.go", Mode: 0o644, Size: 7, Typeflag: tar.TypeReg})
	tw.Write([]byte("package"))
	tw.Close()
	f.env.Export = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(b.Bytes()); return err }
	f.env.Head = func(context.Context) (string, error) { return pickCommit, nil }
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(filepath.Join(filepath.Dir(w.Report), "01-members.png"), []byte("PNG"), 0o600)
		os.WriteFile(w.Report, []byte("任务："+w.Code+"\n步骤：S-"+itoa(w.Step.ID)+"\n尝试：A-"+itoa(w.Step.Attempt.ID)+"\n设计人："+w.Step.Member.Name+"\n设计版本：第 1 版\n"+
			"结论：设计完成\n\n## 方案要点\n- 邀请人决定权限\n\n## 研发验收要点\n- 成员页可以发起邀请\n\n## 设计稿\n| 编号 | 画面 | 文件 |\n|---|---|---|\n| 01 | 成员页入口 | 01-members.png |\n"), 0o600)
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000d1", Credits: 2}, nil
	}
	if err := f.r.Start(f.ctx); err != nil {
		t.Fatal(err)
	}
	id, _, err := team.CreateNeed(f.ctx, f.db, f.env, team.NeedIntake{TeamID: f.team.ID, ModuleID: f.team.Modules[0].ID, MemberID: product.ID, Goal: "加一个邀请家人的入口", Request: rid()})
	if err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	w := f.wait(id, "pending")
	if _, err := team.DecideDesign(f.ctx, f.db, f.env, f.team.ID, team.Decide{Task: id, Step: w.Designs[0].Step, Kind: "approve", Request: rid()}); err != nil {
		t.Fatal(err)
	}
	return f, id
}

// 批准之后、派发之前，批准的那一版设计稿被换掉：研发一次都没有启动，任务停在
// 「自动开始」并写明原因；换回原文件后再试一次，只派发一次。
func TestNeedDispatchStopsWhenApprovedDesignChanged(t *testing.T) {
	f, id := approvedNeed(t)
	w := f.get(id)
	screen := filepath.Join(f.handoff, "agentrelay", w.Code, "design-v1", "01-members.png")
	if err := os.WriteFile(screen, []byte("换过的图"), 0o600); err != nil {
		t.Fatal(err)
	}
	f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4243, time.Now())
		w := f.get(req.Task - team.RunBase)
		os.WriteFile(w.Report, []byte("任务："+w.Code+"\n步骤：S-"+itoa(w.Step.ID)+"\n尝试：A-"+itoa(w.Step.Attempt.ID)+"\n研发人："+w.Step.Member.Name+"\n设计版本：第 1 版\n结论：已完成\n\n## 改动摘要\n- x\n"), 0o600)
		return executor.Result{Outcome: executor.Succeeded, SessionID: "thr-1"}, nil
	}
	f.r.Wake()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if w := f.get(id); w.State == "ready" && w.Hold {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	w = f.get(id)
	if w.State != "ready" || !w.Hold || !strings.Contains(w.Reason, "设计稿") || !strings.Contains(w.Reason, "批准后改过") || f.codex.calls() != 0 {
		t.Fatalf("state %s hold %v reason %q, developer calls %d", w.State, w.Hold, w.Reason, f.codex.calls())
	}
	if !strings.Contains(f.noticesText(), "没有自动开始") {
		t.Fatalf("notices:\n%s", f.noticesText())
	}
	// Wakes while it waits for the owner start nothing.
	for i := 0; i < 3; i++ {
		f.r.Wake()
		time.Sleep(50 * time.Millisecond)
	}
	if f.codex.calls() != 0 {
		t.Fatalf("developer calls %d", f.codex.calls())
	}
	os.WriteFile(screen, []byte("PNG"), 0o600) // as delivered
	if err := f.act(id, "dispatch"); err != nil {
		t.Fatal(err)
	}
	f.r.Wake()
	f.wait(id, "pending")
	var devs, runs int
	f.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&devs)
	f.db.QueryRow("SELECT COUNT(*) FROM team_run r JOIN team_attempt a ON a.id=r.attempt_id JOIN team_step s ON s.id=a.step_id WHERE s.kind='develop' AND s.task_id=?", id).Scan(&runs)
	if f.codex.calls() != 1 || devs != 1 || runs != 1 {
		t.Fatalf("developer calls %d, develop steps %d, runs %d", f.codex.calls(), devs, runs)
	}
}

// 重启恢复：研发派发已记下但没发出去的，重启后重新自动开始一次（不多出批准、
// 研发步骤或尝试）；已经发出去、结果不明的，不重发，写明请到 IDE 里看看。
func TestNeedRestartRecovery(t *testing.T) {
	for _, sent := range []bool{false, true} {
		name := "recorded"
		if sent {
			name = "sent"
		}
		t.Run(name, func(t *testing.T) {
			f, id := approvedNeed(t)
			// Stop the runner's loop from taking it: claim the develop dispatch
			// by hand, as a runner killed right after it did.
			f.codex.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
				cb.OnStarted(4243, time.Now())
				w := f.get(req.Task - team.RunBase)
				os.WriteFile(w.Report, []byte("任务："+w.Code+"\n步骤：S-"+itoa(w.Step.ID)+"\n尝试：A-"+itoa(w.Step.Attempt.ID)+"\n研发人："+w.Step.Member.Name+"\n设计版本：第 1 版\n结论：已完成\n\n## 改动摘要\n- x\n"), 0o600)
				return executor.Result{Outcome: executor.Succeeded, SessionID: "thr-1"}, nil
			}
			f.r.Close()
			job, problem, err := team.Prepare(f.ctx, f.db, f.env, id, 0)
			if err != nil || problem != "" || job == nil {
				t.Fatalf("prepare %v %q %v", job != nil, problem, err)
			}
			run, busy, err := team.Claim(f.ctx, f.db, f.env, job, team.Plan{Tool: "codex", WriteDir: job.WriteDir})
			if err != nil || busy != "" {
				t.Fatal(err, busy)
			}
			if sent {
				if err := team.Sent(f.ctx, f.db, run, 4243, time.Now()); err != nil {
					t.Fatal(err)
				}
			}
			// A new process: recover, start, wake (several times).
			r2 := New(f.r.cfg)
			t.Cleanup(r2.Close)
			if err := r2.Start(f.ctx); err != nil {
				t.Fatal(err)
			}
			for i := 0; i < 3; i++ {
				r2.Wake()
				time.Sleep(100 * time.Millisecond)
			}
			if sent {
				w := f.get(id)
				if w.State != "unclear" || f.codex.calls() != 0 {
					t.Fatalf("state %s, developer calls %d", w.State, f.codex.calls())
				}
			} else {
				f.wait(id, "pending")
				if f.codex.calls() != 1 {
					t.Fatalf("developer calls %d", f.codex.calls())
				}
			}
			var devs, decisions, attempts int
			f.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&devs)
			f.db.QueryRow("SELECT COUNT(*) FROM team_decision WHERE task_id=?", id).Scan(&decisions)
			f.db.QueryRow("SELECT COUNT(*) FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=? AND s.kind='develop'", id).Scan(&attempts)
			if devs != 1 || decisions != 1 || attempts != 1 {
				t.Fatalf("develop steps %d, decisions %d, attempts %d", devs, decisions, attempts)
			}
		})
	}
}
