package evolve

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"agentrelay/internal/team"
)

// gitRepo is an AgentRelay source with main one commit ahead of the
// first: it returns the repository and the first and second commits.
func gitRepo(t *testing.T) (string, string, string) {
	repo := filepath.Join(t.TempDir(), "src")
	run := func(args ...string) string {
		cmd := exec.Command("git", args...)
		cmd.Dir = repo
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@x", "GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@x")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v %s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	os.MkdirAll(repo, 0o755)
	run("init", "-q", "-b", "main")
	os.WriteFile(filepath.Join(repo, "a"), []byte("1"), 0o644)
	run("add", ".")
	run("commit", "-qm", "1")
	v1 := run("rev-parse", "--short=7", "HEAD")
	os.WriteFile(filepath.Join(repo, "a"), []byte("2"), 0o644)
	run("commit", "-qam", "2")
	v2 := run("rev-parse", "--short=7", "HEAD")
	run("update-ref", "refs/remotes/origin/main", "HEAD")
	return repo, v1, v2
}

// gate writes a need (task id) with one gate the owner decided on, and its
// exam.
func (f *fx) gate(task, step int64, kind, decision, said string) {
	f.t.Helper()
	for _, q := range []string{
		`INSERT OR IGNORE INTO team_task(id,team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,state,created_at,updated_at,source_kind) VALUES(?,1,0,'邀请家人','需求','','','v','digest','pending','b',1,3,'[]','d'||?,'closed',0,0,'need')`,
	} {
		if _, err := f.db.Exec(q, task, task); err != nil {
			f.t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`INSERT INTO team_step(id,task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,1,'{}',1,'in'||?,'reported')`, step, task, kind, step); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT INTO team_decision(task_id,step_id,kind,channel,request,report_sha,text,at) VALUES(?,?,?,'console','r'||?,'',?,?)`, task, step, decision, step, said, step); err != nil {
		f.t.Fatal(err)
	}
	if _, err := f.db.Exec(`INSERT OR IGNORE INTO team_exam(task_id,team_id,goal,owner,outcome,at) VALUES(?,1,'g','[]','已结束',0)`, task); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fx) done(title string) int64 {
	f.t.Helper()
	r, err := f.db.Exec(`INSERT INTO evo_item(plan_id,title,source,size,state,task_id,done_told) VALUES(1,?,'信号','小','handed',9,1)`, title)
	if err != nil {
		f.t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

// built marks next generation id built, its App in place.
func (f *fx) built(id int64) {
	f.t.Helper()
	bin := filepath.Join(f.data, "evolve", "candidate-"+itoa(id), "AgentRelay.app", "Contents", "MacOS")
	os.MkdirAll(bin, 0o755)
	os.WriteFile(filepath.Join(bin, "agentrelay"), []byte("#!/bin/sh\n"), 0o755)
	os.WriteFile(filepath.Join(f.data, "evolve", "candidate-"+itoa(id)+".built"), nil, 0o600)
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }

// 改进做完了：在 main 的副本里跑测试、打包（不装）；已经有一份在打或在评时不再开
// 一份；打好了才回放。两代交的一样记持平，不一样的交给评判；有退步不找你升级，手机
// 上告诉你在哪；电脑上「仍然升级」装的就是评测过的那一份。
func TestCandidateRegressed(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	repo, v1, v2 := gitRepo(t)
	var told []Candidate
	s := f.svc(v1)
	s.Repo = func(context.Context) string { return repo }
	s.NotifyCandidate = func(_ context.Context, c Candidate) { told = append(told, c) }
	if err := s.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if out, err := s.Build(ctx); err != nil || out != "" {
		t.Fatalf("nothing done yet: %q %v", out, err)
	}
	item := f.done("交付前核对截图")
	out, err := s.Build(ctx)
	if err != nil || !strings.Contains(out, "开始打下一代 "+v2) || len(f.scripts) != 1 {
		t.Fatalf("%q %v", out, err)
	}
	sc := f.scripts[0]
	for _, want := range []string{"git worktree add --quiet --detach \"$wt\" '" + v2 + "'", "go vet ./...", "go test $again -count=1", "scripts/build-app.sh ||", "candidate-1.built", "git worktree remove --force"} {
		if !strings.Contains(sc, want) {
			t.Fatalf("script lacks %q:\n%s", want, sc)
		}
	}
	if strings.Contains(sc, "--install") {
		t.Fatal("the next generation is installed before it is replayed")
	}
	if err := exec.Command("bash", "-n", "-c", sc).Run(); err != nil {
		t.Fatalf("script syntax: %v", err)
	}
	var cand int64
	f.db.QueryRow("SELECT candidate_id FROM evo_item WHERE id=?", item).Scan(&cand)
	if cand != 1 {
		t.Fatalf("item in candidate %d", cand)
	}
	f.done("另一件")
	if out, _ := s.Build(ctx); out != "" || len(f.scripts) != 1 {
		t.Fatalf("second build while one is open: %q", out)
	}
	if out, _ := s.Upgrade(ctx, "phone", false); !strings.Contains(out, "还在打包或评测") {
		t.Fatal(out)
	}
	if cs, _ := s.Poll(ctx); len(cs) != 0 {
		t.Fatalf("polled before built %+v", cs)
	}
	f.built(1)
	cs, err := s.Poll(ctx)
	if err != nil || len(cs) != 1 || cs[0].State != "built" || len(cs[0].Items) != 1 {
		t.Fatalf("poll %+v %v", cs, err)
	}

	f.gate(7, 70, "develop", "revise", "9 张截图都显示文件不见了")
	f.gate(6, 60, "design", "approve", "")
	s.View = func(_ context.Context, db *sql.DB, refs []team.GateRef) []team.GateView {
		var n int
		db.QueryRow("SELECT COUNT(*) FROM team_exam").Scan(&n)
		if n != 2 {
			t.Errorf("this generation reads %d exams", n)
		}
		var out []team.GateView
		for _, r := range refs {
			out = append(out, team.GateView{Task: r.Task, Step: r.Step, Text: "交给你的 " + itoa(r.Step), Package: "包"})
		}
		return out
	}
	s.RunNext = func(_ context.Context, bin, db, in, out string) error {
		if !strings.HasSuffix(bin, "candidate-1/AgentRelay.app/Contents/MacOS/agentrelay") || filepath.Dir(db) != filepath.Join(f.data, "evolve", "replay-1") {
			t.Errorf("next generation run %s %s", bin, db)
		}
		var req team.ReplayIn
		b, _ := os.ReadFile(in)
		json.Unmarshal(b, &req)
		if req.V != team.ReplayV || len(req.Gates) != 2 {
			t.Errorf("handed %s", b)
		}
		res := team.ReplayOut{V: team.ReplayV, Version: v2}
		for _, r := range req.Gates {
			text := "交给你的 " + itoa(r.Step)
			if r.Step == 70 {
				text += "\n交给用户之前本机核对出的问题：截图打不开"
			}
			res.Gates = append(res.Gates, team.GateView{Task: r.Task, Step: r.Step, Text: text, Package: "包"})
		}
		js, _ := json.Marshal(res)
		return os.WriteFile(out, js, 0o600)
	}
	busy := true
	var asked string
	judge := func(_ context.Context, id int64, prompt func(team.Team, team.Member) string) (team.Ended, bool) {
		if busy {
			return team.Ended{}, true
		}
		asked = prompt(team.Team{Name: "AgentRelay 产品研发团队", Project: repo}, team.Member{Name: "质量工程师", Role: "qa"})
		return team.Ended{OK: true, Credits: 3.5, Reply: "## 评判\n- G1 ｜ 退步 ｜ 交给你之前多了一个本来没有的问题"}, false
	}
	if err := s.Replay(ctx, cs[0], judge, 1000); err != nil {
		t.Fatal(err)
	}
	if c, _ := s.Latest(ctx); c.State != "built" || len(told) != 0 {
		t.Fatalf("busy judge: %+v", c)
	}
	busy = false
	if err := s.Replay(ctx, cs[0], judge, 1000); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Latest(ctx)
	if c.State != "regressed" || c.Up != 0 || c.Same != 1 || c.Down != 1 || c.Credits != 3.5 || len(c.Gates) != 2 || !c.Gates[1].Local {
		t.Fatalf("replayed %+v", c)
	}
	if !strings.Contains(asked, "9 张截图都显示文件不见了") || !strings.Contains(asked, v1) || !strings.Contains(asked, v2) || strings.Contains(asked, "G2") {
		t.Fatalf("prompt:\n%s", asked)
	}
	if _, err := os.Stat(filepath.Join(f.data, "evolve", "replay-1")); !os.IsNotExist(err) {
		t.Fatal("the database copies were left behind")
	}
	if len(told) != 1 {
		t.Fatalf("told %d", len(told))
	}
	title, body, kind := CandidateText(told[0])
	if kind != 1 || !strings.Contains(title, "评测有退步") || !strings.Contains(body, "退步在 T-7 的成品第 1 版：交给你之前多了一个本来没有的问题") {
		t.Fatalf("card %d %s\n%s", kind, title, body)
	}
	if fix, src := FixText(*c); !strings.Contains(fix, "T-7 成品第 1 版") || !strings.Contains(src, v2) {
		t.Fatalf("fix %s / %s", fix, src)
	}
	// Not asked on the phone; 仍然升级 on the Mac installs the replayed copy.
	if _, err := s.Upgrade(ctx, "phone", false); err == nil || !strings.Contains(err.Error(), "仍然升级") {
		t.Fatalf("upgraded with a regression: %v", err)
	}
	out, err = s.Upgrade(ctx, "console", true)
	if err != nil || !strings.Contains(out, "评测过的这一份") || len(f.scripts) != 2 {
		t.Fatalf("%q %v", out, err)
	}
	sw := f.scripts[1]
	if !strings.Contains(sw, "candidate-1/AgentRelay.app") || strings.Contains(sw, "build-app.sh") || !strings.Contains(sw, "agentrelay stop") {
		t.Fatalf("swap script:\n%s", sw)
	}
	if err := exec.Command("bash", "-n", "-c", sw).Run(); err != nil {
		t.Fatalf("script syntax: %v", err)
	}
	c, _ = s.Latest(ctx)
	evs, _ := s.Events(ctx)
	if c.Decided != "force" || len(evs) != 1 || evs[0].To != v2 || !strings.Contains(evs[0].Why, "仍然升级") {
		t.Fatalf("forced %+v %+v", c, evs)
	}
}

// 没有退步：手机上问你升级，升级装的就是评测过的那一份；还没有考题时照实说没回放。
// 下一代的程序不会回放，就是没评成，不找你升级。
func TestCandidatePassedAndFailed(t *testing.T) {
	f := newFx(t)
	ctx := context.Background()
	repo, v1, v2 := gitRepo(t)
	var told []Candidate
	s := f.svc(v1)
	s.Repo = func(context.Context) string { return repo }
	s.NotifyCandidate = func(_ context.Context, c Candidate) { told = append(told, c) }
	f.done("交付前核对截图")
	if _, err := s.Build(ctx); err != nil {
		t.Fatal(err)
	}
	f.built(1)
	cs, _ := s.Poll(ctx)
	never := func(context.Context, int64, func(team.Team, team.Member) string) (team.Ended, bool) {
		t.Error("judged without a difference")
		return team.Ended{}, false
	}
	if err := s.Replay(ctx, cs[0], never, 0); err != nil {
		t.Fatal(err)
	}
	c, _ := s.Latest(ctx)
	if c.State != "passed" || len(told) != 1 {
		t.Fatalf("no exams %+v", c)
	}
	title, body, kind := CandidateText(told[0])
	if kind != 0 || title != "下一代可以升级了" || !strings.Contains(body, "还没有考题") || !strings.Contains(body, "交付前核对截图") {
		t.Fatalf("card %d %s\n%s", kind, title, body)
	}
	out, err := s.Upgrade(ctx, "phone", false)
	if err != nil || !strings.Contains(out, "开始升级到 "+v2) || !strings.Contains(f.scripts[len(f.scripts)-1], "candidate-1/AgentRelay.app") {
		t.Fatalf("%q %v", out, err)
	}
	// Once the upgrade ended it is a new generation: the next one fails
	// because its program cannot replay.
	f.db.Exec("UPDATE evo_event SET state='done'")
	f.gate(7, 70, "develop", "revise", "截图打不开")
	s.View = func(_ context.Context, _ *sql.DB, refs []team.GateRef) []team.GateView {
		return []team.GateView{{Task: refs[0].Task, Step: refs[0].Step, Text: "x", Package: "p"}}
	}
	f.db.Exec("INSERT INTO evo_candidate(from_ver,version,state,app,items,started_at) VALUES(?,?,'built',?,'[]',1)", v1, "ccccccc", filepath.Join(f.data, "evolve", "candidate-1", "AgentRelay.app"))
	s.RunNext = nil
	bin := filepath.Join(f.data, "evolve", "candidate-1", "AgentRelay.app", "Contents", "MacOS", "agentrelay")
	os.WriteFile(bin, []byte("#!/bin/sh\necho '用法：agentrelay setup' >&2\nexit 2\n"), 0o755)
	c, _ = s.Latest(ctx)
	if err := s.Replay(ctx, *c, never, 0); err != nil {
		t.Fatal(err)
	}
	c, _ = s.Latest(ctx)
	if c.State != "failed" || !strings.Contains(c.Problem, "还不会回放") {
		t.Fatalf("old program %+v", c)
	}
	if _, _, kind := CandidateText(*c); kind != 2 {
		t.Fatalf("kind %d", kind)
	}
	if _, err := s.Upgrade(ctx, "phone", false); err == nil || !strings.Contains(err.Error(), "没评成") {
		t.Fatalf("upgraded without a replay: %v", err)
	}
}
