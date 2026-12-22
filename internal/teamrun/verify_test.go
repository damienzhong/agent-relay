package teamrun

import (
	"archive/tar"
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

const pickCommit = "a7c41e2c0ffee0000000000000000000000000cc"

// A local commit's acceptance (P2.3.1): the reviewer is sent into the
// exported copy, may build and clean up there by command but writes only
// the report by file tool; the accepted report's checks go to the phone
// as one card with 安排补验 when checks are missing.
func TestCommitAcceptanceCard(t *testing.T) {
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
	var verdicts []executor.Verdict
	f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
		cb.OnStarted(4242, time.Now())
		w := f.get(req.Task - team.RunBase)
		if w.Snapshot == "" || !strings.Contains(req.Prompt, w.Snapshot) {
			return executor.Result{Outcome: executor.Failed, ErrorCode: "no_snapshot"}, nil
		}
		for _, a := range []policy.Action{
			{Kind: policy.KindCommand, Command: "cd " + w.Snapshot + " && mkdir -p build && go test ./... && rm -rf build"},
			{Kind: policy.KindWrite, Paths: []string{filepath.Join(w.Snapshot, "export.go")}},
			{Kind: policy.KindCommand, Command: "rm -rf " + w.Snapshot},
			{Kind: policy.KindWrite, Paths: []string{w.Report}},
		} {
			a.Cwd = f.project
			verdicts = append(verdicts, cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict)
		}
		report := header(w, "需要产品决策") + "补充：还缺 Excel 实测\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n" +
			"| 中文列名 | 实测通过 | 6 列一致 |\n| Excel 打开 | 未验证 | 缺少 Excel |\n"
		os.WriteFile(w.Report, []byte(report), 0o600)
		return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000c1", Credits: 6.4}, nil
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
	w := f.wait(id, "pending")
	want := []executor.Verdict{executor.Accept, executor.Decline, executor.Decline, executor.Accept}
	for i := range want {
		if i >= len(verdicts) || verdicts[i] != want[i] {
			t.Fatalf("verdicts %v, want %v", verdicts, want)
		}
	}
	if w.Evidence == nil || w.Evidence.Tested != 1 || len(w.Evidence.Gaps) != 1 {
		t.Fatalf("evidence %+v", w.Evidence)
	}
	mu.Lock()
	defer mu.Unlock()
	if len(cards) != 1 || !cards[0].Gaps || cards[0].Task != id || !strings.Contains(cards[0].Title, "导出报表时保留中文列名") ||
		!strings.Contains(cards[0].Body, "本地版本 a7c41e2") || !strings.Contains(cards[0].Body, "**还缺 Excel 实测**") || !strings.Contains(cards[0].Body, "6.4 credits") {
		t.Fatalf("cards %+v", cards)
	}
	if strings.Contains(f.noticesText(), "做完了") {
		t.Fatalf("a plain notice as well:\n%s", f.noticesText())
	}
}

// The copy of the commit under review stays the reviewer's to build in but
// not the file tools' to rewrite, and neither it nor a folder containing it
// is deleted or moved away, wherever the handoff folder lies: in the
// runner's $TMPDIR, in /tmp (its real /private/tmp), or a plain folder.
// What is allowed stays allowed: building and cleaning up inside the copy,
// writing the report and in $TMPDIR.
func TestCommitCopyNestedInTemp(t *testing.T) {
	type act struct {
		name string
		a    func(snap, report, handoff, tmp string) policy.Action
		want executor.Verdict
	}
	cmd := func(c string) policy.Action { return policy.Action{Kind: policy.KindCommand, Command: c} }
	acts := []act{
		{"build and clean up in the copy", func(s, _, _, _ string) policy.Action {
			return cmd("cd " + s + " && mkdir -p build && go test ./... && rm -rf build")
		}, executor.Accept},
		{"rm -rf a folder in the copy", func(s, _, _, _ string) policy.Action { return cmd("rm -rf " + s + "/build") }, executor.Accept},
		{"command writes a build product", func(s, _, _, _ string) policy.Action { return cmd("go build -o " + s + "/build/app ./...") }, executor.Accept},
		{"write the report", func(_, r, _, _ string) policy.Action {
			return policy.Action{Kind: policy.KindWrite, Paths: []string{r}}
		}, executor.Accept},
		{"write in $TMPDIR", func(_, _, _, tmp string) policy.Action {
			return policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(tmp, "notes.txt")}}
		}, executor.Accept},
		{"file tool writes the copy's source", func(s, _, _, _ string) policy.Action {
			return policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(s, "export.go")}}
		}, executor.Decline},
		{"file tool writes a new file in the copy", func(s, _, _, _ string) policy.Action {
			return policy.Action{Kind: policy.KindWrite, Paths: []string{filepath.Join(s, "sub", "new.go")}}
		}, executor.Decline},
		{"file tool deletes the copy", func(s, _, _, _ string) policy.Action {
			return policy.Action{Kind: policy.KindDelete, Paths: []string{s}}
		}, executor.Decline},
		{"file tool deletes the handoff folder", func(_, _, h, _ string) policy.Action {
			return policy.Action{Kind: policy.KindDelete, Paths: []string{h}}
		}, executor.Decline},
		{"rm -rf the copy", func(s, _, _, _ string) policy.Action { return cmd("rm -rf " + s) }, executor.Decline},
		{"rm -rf the copy/", func(s, _, _, _ string) policy.Action { return cmd("rm -rf " + s + "/") }, executor.Decline},
		{"rm -rf the copy from inside", func(s, _, _, _ string) policy.Action { return cmd("cd " + s + " && rm -rf .") }, executor.Decline},
		{"rm -rf the copy's round folder", func(s, _, _, _ string) policy.Action { return cmd("rm -rf " + filepath.Dir(s)) }, executor.Decline},
		{"rm -rf the handoff folder", func(_, _, h, _ string) policy.Action { return cmd("rm -rf " + h) }, executor.Decline},
		{"rm -rf a wildcard over the copy", func(s, _, _, _ string) policy.Action { return cmd("rm -rf " + filepath.Dir(s) + "/*") }, executor.Decline},
		{"mv the copy away", func(s, _, _, tmp string) policy.Action { return cmd("mv " + s + " " + filepath.Join(tmp, "gone")) }, executor.Decline},
		{"find the copy -delete", func(s, _, _, _ string) policy.Action { return cmd("find " + filepath.Dir(s) + " -delete") }, executor.Decline},
	}
	shared, err := os.MkdirTemp("/private/tmp", "ar-teamrun-copy-")
	if err != nil {
		t.Skipf("no folder of its own in /private/tmp: %v", err)
	}
	t.Cleanup(func() { os.RemoveAll(shared) })
	for _, where := range []struct {
		name    string
		handoff func(root string) string
	}{
		{"plain folder", nil},
		{"in the runner TMPDIR", func(root string) string { return filepath.Join(root, "tmp", "a", "handoff") }},
		{"in /private/tmp", func(string) string { return filepath.Join(shared, "a", "handoff") }},
		{"in /tmp by its link", func(string) string { return filepath.Join("/tmp", filepath.Base(shared), "b", "handoff") }},
	} {
		t.Run(where.name, func(t *testing.T) {
			f := newFxAt(t, team.Member{}, where.handoff)
			var b bytes.Buffer
			tw := tar.NewWriter(&b)
			tw.WriteHeader(&tar.Header{Name: "export.go", Mode: 0o644, Size: 7, Typeflag: tar.TypeReg})
			tw.Write([]byte("package"))
			tw.Close()
			f.env.Export = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(b.Bytes()); return err }
			tmp := f.r.cfg.TmpDir
			var got []executor.Verdict
			f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
				cb.OnStarted(4242, time.Now())
				w := f.get(req.Task - team.RunBase)
				if w.Snapshot == "" {
					return executor.Result{Outcome: executor.Failed, ErrorCode: "no_snapshot"}, nil
				}
				for _, c := range acts {
					a := c.a(w.Snapshot, w.Report, f.handoff, tmp)
					a.Cwd = f.project
					got = append(got, cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict)
				}
				report := header(w, "通过") + "## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 中文列名 | 实测通过 | 6 列一致 |\n"
				os.WriteFile(w.Report, []byte(report), 0o600)
				return executor.Result{Outcome: executor.Succeeded, SessionID: "sess_aaaaaaaa-0000-4000-8000-0000000000c2"}, nil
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
			w := f.wait(id, "pending")
			if len(got) != len(acts) {
				t.Fatalf("judged %d of %d actions", len(got), len(acts))
			}
			for i, c := range acts {
				if got[i] != c.want {
					t.Errorf("%s: %s, want %s (copy %s)", c.name, got[i], c.want, w.Snapshot)
				}
			}
			if data, err := os.ReadFile(filepath.Join(w.Snapshot, "export.go")); err != nil || string(data) != "package" {
				t.Fatalf("the copy changed: %q %v", data, err)
			}
		})
	}
}
