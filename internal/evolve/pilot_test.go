package evolve

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/team"
)

type pilotFx struct {
	*fx
	s       *Service
	alive   map[int]bool
	killed  []int
	adopted []int64
	told    []int
	started []int64
}

// newPilotFx is a passed next generation (candidate 1) with a team (2)
// whose team runs the failures are counted on.
func newPilotFx(t *testing.T) *pilotFx {
	f := newFx(t)
	p := &pilotFx{fx: f, alive: map[int]bool{}}
	repo, v1, v2 := gitRepo(t)
	s := f.svc(v1)
	s.Repo = func(context.Context) string { return repo }
	s.Sync = true
	s.Migrations = func(commit string) (bool, string) {
		if commit != v2 {
			t.Errorf("migrations of %s", commit)
		}
		return true, ""
	}
	s.StartPilot = func(bin string, id int64) (int, error) {
		if !strings.HasSuffix(bin, "candidate-1/AgentRelay.app/Contents/MacOS/agentrelay") {
			t.Errorf("trial binary %s", bin)
		}
		p.started = append(p.started, id)
		pid := 4000 + len(p.started)
		p.alive[pid] = true
		return pid, nil
	}
	s.Alive = func(pid int) bool { return p.alive[pid] }
	s.Kill = func(pid int) { p.killed = append(p.killed, pid); p.alive[pid] = false }
	s.Adopt = func(_ context.Context, teamID int64) { p.adopted = append(p.adopted, teamID) }
	s.NotifyPilot = func(_ context.Context, _ Pilot, kind int) { p.told = append(p.told, kind) }
	p.s = s
	for _, q := range []string{
		`INSERT INTO ai_team(id,name,project,handoff,revision) VALUES(2,'AgentRelay 产品研发团队','/x','/y',1)`,
		`INSERT INTO team_task(id,team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,state,created_at,updated_at) VALUES(5,2,0,'t','需求','','','v','digest','pending','b',1,3,'[]','d5','closed',0,0)`,
		`INSERT INTO team_step(id,task_id,kind,member_id,member,round,input_version,state) VALUES(5,5,'design',1,'{}',1,'in5','reported')`,
		`INSERT INTO team_attempt(id,step_id,n,mode,state,created_at) VALUES(5,5,1,'auto','reported',0)`,
	} {
		if _, err := f.db.Exec(q); err != nil {
			t.Fatal(err)
		}
	}
	f.db.Exec(`INSERT INTO evo_config(key,value) VALUES('pilot_team','2')`)
	f.done("交付前核对截图")
	if _, err := s.Build(context.Background()); err != nil {
		t.Fatal(err)
	}
	f.built(1)
	cs, _ := s.Poll(context.Background())
	if err := s.Replay(context.Background(), cs[0], nil, 0); err != nil {
		t.Fatal(err)
	}
	return p
}

func (p *pilotFx) fail(at time.Time, n int) {
	for i := 0; i < n; i++ {
		if _, err := p.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,outcome) VALUES(5,5,1,'kiro','','k','/x',1,'ended',?,'failed')`, at.Add(time.Duration(i)*time.Minute).UnixMilli()); err != nil {
			p.t.Fatal(err)
		}
	}
}

// 点了升级：先给试用团队用一天，这一代不派它的活；故障没超线，满一天问一次全部换；
// 再试一天往后推；全部换先停试用进程再装评测过的那份。
func TestPilotDayThenSwitch(t *testing.T) {
	p := newPilotFx(t)
	ctx := context.Background()
	p.fail(p.now.Add(-7*24*time.Hour), 14) // 1 a day before
	out, err := p.s.Upgrade(ctx, "phone", false)
	if err != nil || !strings.Contains(out, "先给「AgentRelay 产品研发团队」用一天") || len(p.started) != 1 || len(p.scripts) != 1 {
		t.Fatalf("%q %v started %v scripts %d", out, err, p.started, len(p.scripts))
	}
	if sc := p.s.Scope(); sc.Except != 2 || sc.Has(2) || !sc.Has(1) {
		t.Fatalf("scope %+v", sc)
	}
	if !p.s.OnTrial(ctx, 5) {
		t.Fatal("task 5 is the trial team's")
	}
	if len(p.told) != 1 || p.told[0] != 1 {
		t.Fatalf("told %v", p.told)
	}
	pl, _ := p.s.LatestPilot(ctx)
	if pl.Base != 1 || pl.Line() != 1+Extra || !pl.Alive || pl.TeamName != "AgentRelay 产品研发团队" {
		t.Fatalf("pilot %+v", pl)
	}
	title, body := PilotText(*pl, 1)
	if title != "下一代开始试用" || !strings.Contains(body, "手机、控制台、对话和其他团队还在这一代") {
		t.Fatalf("%s\n%s", title, body)
	}
	if out, _ := p.s.Upgrade(ctx, "phone", false); !strings.Contains(out, "正在给") {
		t.Fatalf("second upgrade %q", out)
	}
	// Under the line: nothing.
	p.now = p.now.Add(3 * time.Hour)
	p.fail(p.now.Add(-time.Hour), 3)
	if err := p.s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	if pl, _ := p.s.LatestPilot(ctx); pl.State != "running" || len(p.told) != 1 {
		t.Fatalf("under the line %+v %v", pl, p.told)
	}
	// The day over: asked once.
	p.now = p.now.Add(22 * time.Hour)
	p.s.Check(ctx)
	p.s.Check(ctx)
	if len(p.told) != 2 || p.told[1] != 2 {
		t.Fatalf("day over %v", p.told)
	}
	if out, _ := p.s.Again(ctx); !strings.Contains(out, "再试一天") {
		t.Fatal(out)
	}
	p.s.Check(ctx)
	if len(p.told) != 2 {
		t.Fatalf("asked again at once %v", p.told)
	}
	p.now = p.now.Add(25 * time.Hour)
	p.s.Check(ctx)
	if len(p.told) != 3 || p.told[2] != 2 {
		t.Fatalf("second day %v", p.told)
	}
	out, err = p.s.Switch(ctx, "phone")
	if err != nil || !strings.Contains(out, "全部换") || len(p.killed) != 1 || len(p.scripts) != 2 {
		t.Fatalf("%q %v killed %v", out, err, p.killed)
	}
	sw := p.scripts[1]
	if !strings.Contains(sw, "candidate-1/AgentRelay.app") || !strings.Contains(sw, "pkill -TERM -f 'agentrelay serve --pilot'") {
		t.Fatalf("swap script:\n%s", sw)
	}
	if err := exec.Command("bash", "-n", "-c", sw).Run(); err != nil {
		t.Fatalf("script syntax: %v", err)
	}
	if pl, _ := p.s.LatestPilot(ctx); pl.State != "switched" || p.s.Scope().Except != 0 || len(p.adopted) != 1 {
		t.Fatalf("switched %+v adopted %v", pl, p.adopted)
	}
	// The next generation starts: the trial is settled as switched.
	v2 := pl.Version
	next := p.svc(v2)
	next.Alive = p.s.Alive
	if err := next.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if pl, _ := next.LatestPilot(ctx); pl.State != "switched" {
		t.Fatalf("after the switch %+v", pl)
	}
}

// 故障超线自动停：停掉试用进程，团队接回这一代，告诉你；交给研发修建成一个需求。试用
// 进程自己没了也停。重启后同一代接着试用（进程重新起），换了一代就结束试用。
func TestPilotStops(t *testing.T) {
	p := newPilotFx(t)
	ctx := context.Background()
	if _, err := p.s.Upgrade(ctx, "console", false); err != nil {
		t.Fatal(err)
	}
	p.now = p.now.Add(2 * time.Hour)
	p.fail(p.now.Add(-time.Hour), Extra)
	if err := p.s.Check(ctx); err != nil {
		t.Fatal(err)
	}
	pl, _ := p.s.LatestPilot(ctx)
	if pl.State != "stopped" || !strings.Contains(pl.Why, "故障 3 次") || len(p.killed) != 1 || len(p.adopted) != 1 || p.adopted[0] != 2 || p.s.Scope().Except != 0 {
		t.Fatalf("stopped %+v killed %v adopted %v", pl, p.killed, p.adopted)
	}
	if len(p.told) != 2 || p.told[1] != 3 {
		t.Fatalf("told %v", p.told)
	}
	title, body := PilotText(*pl, 3)
	if title != "试用停了" || !strings.Contains(body, "回到 ") {
		t.Fatalf("%s\n%s", title, body)
	}
	if out, _ := p.s.FixPilot(ctx, pl.ID, 0, func(context.Context, int64) (team.Env, error) { return team.Env{}, nil }); !strings.Contains(out, "没有研发 AgentRelay 自己的团队") {
		t.Fatalf("fix %q", out)
	}
	// Tried again (another 升级), the process dies by itself.
	p.db.Exec("UPDATE evo_candidate SET decided=''")
	if _, err := p.s.Upgrade(ctx, "console", false); err != nil {
		t.Fatal(err)
	}
	pl, _ = p.s.LatestPilot(ctx)
	if pl.State != "running" || len(p.started) != 2 {
		t.Fatalf("second trial %+v", pl)
	}
	// This generation restarts and the trial process is gone: started again.
	for pid := range p.alive {
		p.alive[pid] = false
	}
	same := p.svc(p.s.Version)
	same.Repo, same.StartPilot, same.Alive, same.Kill, same.Adopt, same.NotifyPilot = p.s.Repo, p.s.StartPilot, p.s.Alive, p.s.Kill, p.s.Adopt, p.s.NotifyPilot
	if err := same.Start(ctx); err != nil {
		t.Fatal(err)
	}
	if len(p.started) != 3 || same.Scope().Except != 2 {
		t.Fatalf("restarted %v scope %+v", p.started, same.Scope())
	}
	// Then it dies: stopped at the next check.
	for pid := range p.alive {
		p.alive[pid] = false
	}
	same.Check(ctx)
	if pl, _ := same.LatestPilot(ctx); pl.State != "stopped" || !strings.Contains(pl.Why, "自己退出了") {
		t.Fatalf("died %+v", pl)
	}
	// 停止试用 with none running.
	if out, _ := same.StopPilot(ctx, "x"); !strings.Contains(out, "没有在试用") {
		t.Fatal(out)
	}
}

// 要改已有的表，不试用，直接换；回到选研发 AgentRelay 自己的团队当试用团队。
func TestPilotNotTried(t *testing.T) {
	p := newPilotFx(t)
	ctx := context.Background()
	p.s.Migrations = func(string) (bool, string) { return false, "下一代的数据库升级 0040_x.sql 改了已有的表" }
	out, err := p.s.Upgrade(ctx, "phone", false)
	if err != nil || !strings.Contains(out, "这次不试用（下一代的数据库升级 0040_x.sql 改了已有的表），直接换") || len(p.started) != 0 {
		t.Fatalf("%q %v", out, err)
	}
	if id, name, _ := p.s.PilotTeam(ctx); id != 2 || name != "AgentRelay 产品研发团队" {
		t.Fatalf("pilot team %d %s", id, name)
	}
	if out, _ := p.s.SetPilotTeam(ctx, 0); !strings.Contains(out, "研发 AgentRelay 自己的团队") {
		t.Fatal(out)
	}
	if id, _, _ := p.s.PilotTeam(ctx); id != 0 {
		t.Fatalf("no evolution team here, got %d", id)
	}
	if _, err := p.s.SetPilotTeam(ctx, 99); err == nil {
		t.Fatal("a team that is not there")
	}
}

// 下一代的数据库升级只加表和列才试用：从 git 里读下一代的迁移文件，和这一代的比。
func TestAdditive(t *testing.T) {
	f := newFx(t)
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
	mig := filepath.Join(repo, "internal", "store", "migrations")
	os.MkdirAll(mig, 0o755)
	src, _ := filepath.Glob(filepath.Join("..", "store", "migrations", "*.sql"))
	for _, p := range src {
		b, _ := os.ReadFile(p)
		os.WriteFile(filepath.Join(mig, filepath.Base(p)), b, 0o644)
	}
	run("init", "-q", "-b", "main")
	run("add", ".")
	run("commit", "-qm", "1")
	same := run("rev-parse", "HEAD")
	os.WriteFile(filepath.Join(mig, "9998_add.sql"), []byte("-- 改了已有的表？不，只是注释里提到 DROP TABLE。\nCREATE TABLE x (a INTEGER);\nALTER TABLE x ADD COLUMN b TEXT;\n"), 0o644)
	run("add", ".")
	run("commit", "-qm", "2")
	add := run("rev-parse", "HEAD")
	os.WriteFile(filepath.Join(mig, "9999_drop.sql"), []byte("DROP TABLE x;\n"), 0o644)
	run("add", ".")
	run("commit", "-qm", "3")
	drop := run("rev-parse", "HEAD")
	s := f.svc("v")
	s.Repo = func(context.Context) string { return repo }
	ctx := context.Background()
	for _, c := range []struct {
		commit string
		ok     bool
		why    string
	}{{same, true, ""}, {add, true, ""}, {drop, false, "9999_drop.sql 改了已有的表"}, {"nonesuch", false, "读不到"}} {
		ok, why := s.Additive(ctx, c.commit)
		if ok != c.ok || !strings.Contains(why, c.why) {
			t.Fatalf("%s: %v %q", c.commit, ok, why)
		}
	}
}
