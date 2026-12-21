package teamrun

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/idesessions"
	"agentrelay/internal/policy"
	"agentrelay/internal/team"
)

// A team dispatch runs with the PATH recorded for the project's folder,
// like a phone task in that folder.
func TestTeamRunUsesTheFolderPath(t *testing.T) {
	f := newFx(t, team.Member{})
	path := filepath.Join(f.home, ".local", "bin") + ":/opt/homebrew/bin:/usr/bin:/bin"
	f.exec("UPDATE workspace_root SET login_path=?", path)
	f.kiro.do = f.reviewer("sess_aaaaaaaa-0000-4000-8000-00000000000e", 0)
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	f.wait(id, "pending")
	if got := f.kiro.req(0).Env.Path; got != path {
		t.Fatalf("PATH %q", got)
	}
}

// The dispatch may read its own session's output logs (Kiro's
// tool-outputs, under kiro-home-ide or ~/.kiro), not another session's or
// the rest of AgentRelay's data; a new 专属会话's once it is known. /tmp is
// a temporary folder like $TMPDIR: what is inside may be written and
// deleted, not /tmp itself nor all of it (rm -rf /tmp/*, find /tmp
// -delete: policy.RuleDeleteTmp, asked about, so refused here).
func TestTeamRunOutputsAndTmp(t *testing.T) {
	for _, own := range []bool{false, true} {
		f := newFx(t, team.Member{})
		sid := "sess_99999999-9999-4999-8999-999999999999"
		if !own {
			f.exec("UPDATE team_member SET session_id=? WHERE id=?", sid, f.qa.ID)
		}
		hash := idesessions.HashDir(f.project)
		ide := filepath.Join(f.r.cfg.AppData, "kiro-home-ide", "sessions", hash)
		mine := filepath.Join(ide, sid, "tool-outputs", "execute_bash-1.log")
		other := filepath.Join(ide, "sess_88888888-8888-4888-8888-888888888888", "tool-outputs", "x.log")
		home := filepath.Join(f.home, ".kiro", "sessions", hash, sid, "tool-outputs", "y.log")
		var got []executor.Verdict
		acts := []policy.Action{
			{Kind: policy.KindRead, Paths: []string{mine}},
			{Kind: policy.KindRead, Paths: []string{home}},
			{Kind: policy.KindCommand, Command: "tail -n 50 " + mine},
			{Kind: policy.KindRead, Paths: []string{other}},
			{Kind: policy.KindRead, Paths: []string{filepath.Join(f.r.cfg.AppData, "agentrelay.db")}},
			{Kind: policy.KindWrite, Paths: []string{mine}},
			{Kind: policy.KindWrite, Paths: []string{"/private/tmp/kiro-img/a.jpg"}},
			{Kind: policy.KindDelete, Paths: []string{"/tmp/kiro-img/a.jpg"}},
			{Kind: policy.KindCommand, Command: "rm /tmp/kiro-img/a.jpg"},
			{Kind: policy.KindCommand, Command: "rm -rf /tmp/kiro-img"},
			{Kind: policy.KindCommand, Command: "mkdir -p /tmp/kiro-img && echo x > /tmp/kiro-img/n.txt"},
			{Kind: policy.KindCommand, Command: "rm -rf /tmp"},
			{Kind: policy.KindCommand, Command: "rm -rf /private/tmp/"},
			{Kind: policy.KindDelete, Paths: []string{"/private/tmp"}},
			// All of /tmp by a wildcard or find -delete is refused; a
			// file or folder in it, and what is in that folder, are not.
			{Kind: policy.KindCommand, Command: "rm -rf /tmp/*"},
			{Kind: policy.KindCommand, Command: "rm -rf /private/tmp/*"},
			{Kind: policy.KindCommand, Command: "find /tmp -delete"},
			{Kind: policy.KindCommand, Command: "cd /tmp && rm -rf *"},
			{Kind: policy.KindCommand, Command: "rm -rf /tmp/kiro-img/*"},
			{Kind: policy.KindCommand, Command: "find /tmp/kiro-img -name '*.jpg' -delete"},
		}
		want := []executor.Verdict{executor.Accept, executor.Accept, executor.Accept, executor.Decline, executor.Decline, executor.Decline,
			executor.Accept, executor.Accept, executor.Accept, executor.Accept, executor.Accept, executor.Decline, executor.Decline, executor.Decline,
			executor.Decline, executor.Decline, executor.Decline, executor.Decline, executor.Accept, executor.Accept}
		f.kiro.do = func(ctx context.Context, n int, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
			cb.OnStarted(4242, time.Now())
			if own {
				cb.OnSession(sid)
			}
			for _, a := range acts {
				a.Cwd = f.project
				got = append(got, cb.OnJudge(ctx, executor.ActionRequest{Action: a}).Verdict)
			}
			w := f.get(req.Task - team.RunBase)
			os.WriteFile(w.Report, []byte(header(w, "通过")), 0o600)
			return executor.Result{Outcome: executor.Succeeded, SessionID: sid}, nil
		}
		f.r.Start(f.ctx)
		id := f.create(1)
		f.r.Wake()
		f.wait(id, "pending")
		for i := range acts {
			if got[i] != want[i] {
				t.Errorf("own=%v %s %v %q: %s, want %s", own, acts[i].Kind, acts[i].Paths, acts[i].Command, got[i], want[i])
			}
		}
	}
}

// A commit to compare against is exported to a temporary folder (the
// package says how); unpacking or writing it anywhere else, and git
// worktree add (it writes the project's .git), are refused.
func TestTeamRunBaselineExport(t *testing.T) {
	p := newParentFx(t, false)
	if err := os.MkdirAll(filepath.Join(p.sibling, ".git"), 0o700); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		cmd  string
		want executor.Verdict
	}{
		{"mkdir -p /tmp/ar-base && git archive 8054257 | tar -x -C /tmp/ar-base", executor.Accept},
		{"git -C " + p.project + " archive main | tar -xf - -C /private/tmp/ar-base", executor.Accept},
		{"git archive --format=tar -o /tmp/ar-base.tar main && tar -xf /tmp/ar-base.tar -C /tmp/ar-base", executor.Accept},
		{"git archive main | tar --extract --directory=" + p.r.cfg.TmpDir + "/base", executor.Accept},
		{"cd /tmp/ar-base && go test ./... && diff -ru /tmp/ar-base/internal " + p.project + "/internal", executor.Accept},
		{"git -C /tmp/ar-base init -q && git -C /tmp/ar-base worktree add /tmp/ar-wt", executor.Accept},
		{"rm -rf /tmp/ar-base", executor.Accept},
		{"git archive main | tar -x", executor.Decline},
		{"git archive main | tar -x -C ../projB", executor.Decline},
		{"git archive main | tar -x -C " + p.project + "/base", executor.Decline},
		{"git archive main | tar -x -C \"$BASE\"", executor.Decline},
		{"tar xf /tmp/ar-base.tar", executor.Decline},
		{"git archive -o base.tar main", executor.Decline},
		{"git worktree add /tmp/ar-wt main", executor.Decline},
		{"git -C ../projB worktree add /tmp/ar-wt main", executor.Decline},
		{"git --git-dir=.git worktree add /tmp/ar-wt main", executor.Decline},
		{"tar -tf /tmp/ar-base.tar", executor.Accept},
		{"tar -czf /tmp/ar.tgz internal", executor.Accept},
	}
	got := p.judged(func(w *team.Work) []policy.Action {
		var as []policy.Action
		for _, c := range cases {
			as = append(as, policy.Action{Kind: policy.KindCommand, Command: c.cmd, Cwd: p.project})
		}
		return as
	})
	for i, c := range cases {
		if got[i] != c.want {
			t.Errorf("%q: %s, want %s", c.cmd, got[i], c.want)
		}
	}
	pkg, err := os.ReadFile(p.get(p.lastTask()).Package)
	if err != nil || !strings.Contains(string(pkg), "git -C <项目> archive <提交> | tar -x -C /tmp/<新文件夹>") || !strings.Contains(string(pkg), "不动项目的 .git") {
		t.Fatalf("package %v:\n%s", err, pkg)
	}
}

// lastTask is the newest task.
func (f *fx) lastTask() int64 {
	var id int64
	f.db.QueryRow("SELECT MAX(id) FROM team_task").Scan(&id)
	return id
}

// A new 专属会话 is opened where OwnFolder says (the owner's IDE window on
// the parent folder): kiro-cli runs there, as for a bound session opened
// there; the cards say where to find the session.
func TestOwnSessionInTheIDEFolder(t *testing.T) {
	f := newFx(t, team.Member{})
	parent := filepath.Dir(f.project)
	f.r.cfg.OwnFolder = func(project string) string { return parent }
	sid := "sess_aaaaaaaa-0000-4000-8000-0000000000aa"
	f.kiro.do = f.reviewer(sid, 0.5)
	f.r.Start(f.ctx)
	id := f.create(1)
	f.r.Wake()
	f.wait(id, "pending")
	req := f.kiro.req(0)
	if req.Workspace != parent || req.Kind != executor.WorkspacePlain || req.SessionID != "" || !strings.Contains(req.Prompt, "上级文件夹 "+parent) {
		t.Fatalf("request %+v", req)
	}
	n := f.noticesText()
	if !strings.Contains(n, "**到哪里找**：在 Kiro IDE 里打开文件夹 "+parent+" 的窗口，在会话列表里找这个新会话") ||
		!strings.Contains(n, "在会话列表里找「…0000aa」") {
		t.Fatalf("notices:\n%s", n)
	}
}
