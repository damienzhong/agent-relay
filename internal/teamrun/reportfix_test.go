package teamrun

import (
	"context"
	"os"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/team"
)

const fixSession = "sess_aaaaaaaa-0000-4000-8000-0000000000ff"

// writer is a turn that writes the report with the given header and
// spends credits.
func (f *fx) writer(header func(w *team.Work) string, credits float64) func(context.Context, int, executor.Request, executor.Callbacks) (executor.Result, error) {
	return func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		if err := cb.OnStarted(4242+n, time.Now()); err != nil {
			return executor.Result{}, err
		}
		w := f.get(req.Task - team.RunBase)
		if err := os.WriteFile(w.Report, []byte(header(w)), 0o600); err != nil {
			return executor.Result{}, err
		}
		return executor.Result{Outcome: executor.Succeeded, SessionID: fixSession, Reply: "写好了", Credits: credits, TookFromIDE: true}, nil
	}
}

// turns plays the given turns in order, one per call.
func turns(ts ...func(context.Context, int, executor.Request, executor.Callbacks) (executor.Result, error)) func(context.Context, int, executor.Request, executor.Callbacks) (executor.Result, error) {
	return func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		return ts[(n-1)%len(ts)](ctx, n, req, cb)
	}
}

func (f *fx) events(id int64, kind string) int {
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_event WHERE task_id=? AND kind=?", id, kind).Scan(&n)
	return n
}

// The trial run's report: a conclusion with words after it. AgentRelay asks
// the same session once to fix only the header; the fixed report is taken
// as 「AgentRelay 执行」, one run, credits added up, one 开始 card.
func TestReportHeaderFixedInTheSameSession(t *testing.T) {
	f := newFx(t, team.Member{})
	f.kiro.do = turns(
		f.writer(func(w *team.Work) string {
			return header(w, "通过（有两条不阻塞的遗留项，见问题记录）")
		}, 5.0),
		f.writer(func(w *team.Work) string { return header(w, "通过") + "补充：有两条不阻塞的遗留项\n" }, 0.25),
	)
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "pending")
	if f.kiro.calls() != 2 || !strings.Contains(w.Reason, "AgentRelay 执行") || w.Run == nil || w.Run.Credits != 5.25 || w.Run.State != "ended" {
		t.Fatalf("calls %d reason %q run %+v", f.kiro.calls(), w.Reason, w.Run)
	}
	var runs int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run WHERE task_id=?", id).Scan(&runs)
	if runs != 1 || f.events(id, "report_fix") != 1 {
		t.Fatalf("runs %d fix events %d", runs, f.events(id, "report_fix"))
	}
	if last := w.Artifacts[len(w.Artifacts)-1]; last.Kind != "report" || last.Origin != "executed" {
		t.Fatalf("artifact %+v", last)
	}
	fix := f.kiro.req(1)
	if fix.SessionID != fixSession || fix.Model != f.kiro.req(0).Model || fix.Loose != f.kiro.req(0).Loose ||
		!strings.Contains(fix.Prompt, "只改报告 "+w.Report+" 开头的这几行") || !strings.Contains(fix.Prompt, "不要重做验收") ||
		!strings.Contains(fix.Prompt, "「结论」只能写") || !strings.Contains(fix.Prompt, "用「补充：」开头") {
		t.Fatalf("fix request %+v", fix)
	}
	n := f.noticesText()
	if strings.Count(n, "开始了") != 1 || !strings.Contains(n, "5.25") {
		t.Fatalf("notices:\n%s", n)
	}
}

// Still wrong after the one request: it waits for the report and says so;
// a missing 结论 line is a form problem too.
func TestReportHeaderFixAskedOnce(t *testing.T) {
	f := newFx(t, team.Member{})
	noVerdict := func(w *team.Work) string { return strings.Replace(header(w, "通过"), "结论：通过\n", "", 1) }
	f.kiro.do = turns(f.writer(noVerdict, 1), f.writer(func(w *team.Work) string { return header(w, "基本通过") }, 1))
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	w := f.wait(id, "waiting")
	if f.kiro.calls() != 2 || !strings.Contains(w.Reason, "已经自动请验收成员改过一次报告开头") || !strings.Contains(w.Reason, "「结论」只能写") {
		t.Fatalf("calls %d reason %q", f.kiro.calls(), w.Reason)
	}
	// 「再试一次」 of the same attempt does not ask again.
	f.exec("UPDATE team_task SET state='ready', hold=0 WHERE id=?", id)
	f.exec("UPDATE team_attempt SET state='prepared' WHERE id=?", w.Step.Attempt.ID)
	f.kiro.do = turns(f.writer(noVerdict, 1))
	f.r.Wake()
	f.wait(id, "waiting")
	if f.kiro.calls() != 3 || f.events(id, "report_fix") != 1 {
		t.Fatalf("calls %d fix events %d", f.kiro.calls(), f.events(id, "report_fix"))
	}
}

// A report of another version or member (错配) is never asked about.
func TestReportMismatchNotAsked(t *testing.T) {
	for name, wrong := range map[string]func(w *team.Work) string{
		"version": func(w *team.Work) string {
			return strings.Replace(header(w, "通过（备注）"), w.Version, strings.Repeat("0", 40), 1)
		},
		"member": func(w *team.Work) string {
			return strings.Replace(header(w, "通过（备注）"), "验收人："+w.Step.Member.Name, "验收人：别人", 1)
		},
		"task": func(w *team.Work) string {
			return strings.Replace(header(w, "通过（备注）"), "任务："+w.Code, "任务：T-99", 1)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFx(t, team.Member{})
			f.kiro.do = turns(f.writer(wrong, 1))
			f.r.Start(f.ctx)
			id := f.create(1)
			f.r.Wake()
			w := f.wait(id, "waiting")
			if f.kiro.calls() != 1 || f.events(id, "report_fix") != 0 || strings.Contains(w.Reason, "改过一次") {
				t.Fatalf("calls %d reason %q", f.kiro.calls(), w.Reason)
			}
		})
	}
}
