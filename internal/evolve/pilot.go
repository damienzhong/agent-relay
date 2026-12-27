package evolve

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// 自我进化第三段：先给一个团队试用一天 (13j-pilot): when the owner taps
// 升级 on a next generation the replay passed, it does not replace this
// one at once. It runs as a second background process (`agentrelay serve
// --pilot <id>`) that looks after one team only, the trial team (the
// evolution team unless the owner picked another): its dispatches,
// checks and retros. This generation keeps the phone, the console, the
// chats, releases and every other team, and posts what the trial process
// has for the owner. A day later, failures not past the line, the owner
// is asked to switch everything (全部换); past it (the team's daily
// average + Extra), the trial stops by itself and the team comes back
// here, what was under way recovered (a dispatch sent becomes 待核对).
// A next generation that changes existing tables is not tried: it is
// installed as before.

// PilotDay is how long a trial runs before the owner is asked.
const PilotDay = 24 * time.Hour

// PilotStopWait is how long a trial process may take to stop.
const PilotStopWait = 90 * time.Second

// Pilot is a trial.
type Pilot struct {
	ID        int64   `json:"id"`
	Candidate int64   `json:"candidate"`
	Team      int64   `json:"team"`
	TeamName  string  `json:"team_name"`
	From      string  `json:"from"`
	Version   string  `json:"version"`
	State     string  `json:"state"` // running, stopped, switched, failed
	Why       string  `json:"why,omitempty"`
	Base      float64 `json:"base"`
	Failures  int     `json:"failures"`
	Runs      int     `json:"runs"`
	Alive     bool    `json:"alive"`
	At        int64   `json:"at"`
	Ends      int64   `json:"ends_at"`
	Ended     int64   `json:"ended_at"`
	pid       int
	told      int
}

// Line is the failures that stop the trial by themselves.
func (p Pilot) Line() float64 { return p.Base + Extra }

// pilotState caches the team on trial for the team runner (read often).
type pilotState struct {
	mu     sync.Mutex
	loaded bool
	team   int64
}

const pilotCols = "p.id,p.candidate_id,p.team_id,COALESCE(t.name,''),p.from_ver,p.version,p.state,p.why,p.base,p.pid,p.told,p.started_at,p.ends_at,p.ended_at"

func (s *Service) pilots(ctx context.Context, where string, args ...any) ([]Pilot, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+pilotCols+" FROM evo_pilot p LEFT JOIN ai_team t ON t.id=p.team_id WHERE "+where+" ORDER BY p.id DESC LIMIT 10", args...)
	if err != nil {
		return nil, err
	}
	var out []Pilot
	for rows.Next() {
		var p Pilot
		if err := rows.Scan(&p.ID, &p.Candidate, &p.Team, &p.TeamName, &p.From, &p.Version, &p.State, &p.Why, &p.Base, &p.pid, &p.told, &p.At, &p.Ends, &p.Ended); err != nil {
			rows.Close()
			return nil, err
		}
		out = append(out, p)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		p := &out[i]
		to := p.Ended
		if to == 0 {
			to = s.now().UnixMilli()
		}
		if p.Failures, p.Runs, err = teamRuns(ctx, s.DB, p.Team, p.At, to); err != nil {
			return nil, err
		}
		p.Alive = p.State == "running" && s.alive(p.pid)
	}
	return out, nil
}

// teamRuns are team's failures and dispatches in [from, to).
func teamRuns(ctx context.Context, db *sql.DB, teamID, from, to int64) (failures, runs int, err error) {
	err = db.QueryRowContext(ctx, `SELECT COALESCE(SUM(CASE WHEN r.outcome IN ('failed','not_sent') OR r.state='unclear' THEN 1 ELSE 0 END),0),COUNT(*)
 FROM team_run r JOIN team_task t ON t.id=r.task_id WHERE t.team_id=? AND r.created_at>=? AND r.created_at<?`, teamID, from, to).Scan(&failures, &runs)
	return
}

// LatestPilot is the newest trial (nil: none).
func (s *Service) LatestPilot(ctx context.Context) (*Pilot, error) {
	ps, err := s.pilots(ctx, "1=1")
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return &ps[0], nil
}

func (s *Service) pilotOf(ctx context.Context, id int64) (*Pilot, error) {
	ps, err := s.pilots(ctx, "p.id=?", id)
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return &ps[0], nil
}

func (s *Service) running(ctx context.Context) (*Pilot, error) {
	ps, err := s.pilots(ctx, "p.state='running'")
	if err != nil || len(ps) == 0 {
		return nil, err
	}
	return &ps[0], nil
}

// Scope is the teams this generation looks after: every team but the one
// on trial.
func (s *Service) Scope() team.Scope {
	s.pilot.mu.Lock()
	defer s.pilot.mu.Unlock()
	if !s.pilot.loaded {
		var id int64
		if err := s.DB.QueryRow("SELECT team_id FROM evo_pilot WHERE state='running' ORDER BY id DESC LIMIT 1").Scan(&id); err != nil && !errors.Is(err, sql.ErrNoRows) {
			s.logf("pilot scope: %v", err)
			return team.Scope{}
		}
		s.pilot.team, s.pilot.loaded = id, true
	}
	return team.Scope{Except: s.pilot.team}
}

func (s *Service) setScope(teamID int64) {
	s.pilot.mu.Lock()
	s.pilot.team, s.pilot.loaded = teamID, true
	s.pilot.mu.Unlock()
}

// OnTrial reports whether task belongs to the team on trial (its
// dispatches run in the trial process).
func (s *Service) OnTrial(ctx context.Context, task int64) bool {
	sc := s.Scope()
	if sc.Except == 0 {
		return false
	}
	var t int64
	if err := s.DB.QueryRowContext(ctx, "SELECT team_id FROM team_task WHERE id=?", task).Scan(&t); err != nil {
		return false
	}
	return t == sc.Except
}

// AskStop asks the trial process to stop task's dispatch (停止, 取消 in
// the console).
func (s *Service) AskStop(ctx context.Context, task int64) error {
	_, err := s.DB.ExecContext(ctx, "INSERT INTO pilot_stop(task_id,at) VALUES(?,?)", task, s.now().UnixMilli())
	return err
}

// PilotTeam is the trial team: the one the owner picked, else the
// evolution team (0: none).
func (s *Service) PilotTeam(ctx context.Context) (int64, string, error) {
	var v string
	err := s.DB.QueryRowContext(ctx, "SELECT value FROM evo_config WHERE key='pilot_team'").Scan(&v)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return 0, "", err
	}
	if id, _ := strconv.ParseInt(v, 10, 64); id > 0 {
		var name string
		if err := s.DB.QueryRowContext(ctx, "SELECT name FROM ai_team WHERE id=?", id).Scan(&name); err == nil {
			return id, name, nil
		}
	}
	t, _, err := team.EvoTeam(ctx, s.DB)
	if err != nil || t == nil {
		return 0, "", err
	}
	return t.ID, t.Name, nil
}

// SetPilotTeam picks the trial team (0: the evolution team again).
func (s *Service) SetPilotTeam(ctx context.Context, id int64) (string, error) {
	if id == 0 {
		_, err := s.DB.ExecContext(ctx, "DELETE FROM evo_config WHERE key='pilot_team'")
		return "好，试用团队用研发 AgentRelay 自己的团队。", err
	}
	var name string
	if err := s.DB.QueryRowContext(ctx, "SELECT name FROM ai_team WHERE id=?", id).Scan(&name); err != nil {
		return "", Invalid("找不到这个团队了，请刷新。")
	}
	if _, err := s.DB.ExecContext(ctx, "INSERT INTO evo_config(key,value) VALUES('pilot_team',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value", strconv.FormatInt(id, 10)); err != nil {
		return "", err
	}
	return "好，以后每次升级先给「" + name + "」用一天。", nil
}

var changesTablesRE = regexp.MustCompile(`(?i)\bwritable_schema\b|\bDROP\s+(TABLE|COLUMN|INDEX|VIEW|TRIGGER)\b|\bRENAME\b`)

// Additive says whether main at commit only adds to the database (new
// tables, columns, indexes, rows): this generation keeps working on it.
// It reads the migrations from git; why says what is not additive.
func (s *Service) Additive(ctx context.Context, commit string) (bool, string) {
	if s.Migrations != nil {
		return s.Migrations(commit)
	}
	repo := ""
	if s.Repo != nil {
		repo = s.Repo(ctx)
	}
	if repo == "" {
		return false, "找不到 AgentRelay 的源码"
	}
	git := func(args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "PATH="+s.path())
		out, err := cmd.Output()
		return string(out), err
	}
	list, err := git("ls-tree", "--name-only", commit+":internal/store/migrations")
	if err != nil {
		return false, "读不到下一代的数据库升级"
	}
	have := map[string]bool{}
	for _, n := range store.Migrations() {
		have[n] = true
	}
	var names []string
	for _, n := range strings.Split(strings.TrimSpace(list), "\n") {
		if strings.HasSuffix(n, ".sql") {
			names = append(names, n)
		}
	}
	if len(names) < len(have) {
		return false, "下一代的数据库比这一代旧"
	}
	for _, n := range names {
		if have[n] {
			continue
		}
		body, err := git("show", commit+":internal/store/migrations/"+n)
		if err != nil {
			return false, "读不到下一代的数据库升级 " + n
		}
		// Comments say what they like.
		var code []string
		for _, l := range strings.Split(body, "\n") {
			if !strings.HasPrefix(strings.TrimSpace(l), "--") {
				code = append(code, l)
			}
		}
		if changesTablesRE.MatchString(strings.Join(code, "\n")) {
			return false, "下一代的数据库升级 " + n + " 改了已有的表"
		}
	}
	return true, ""
}

// baseOf is team's failures per day over the two weeks before at.
func baseOf(ctx context.Context, db *sql.DB, teamID, at int64) (float64, error) {
	f, _, err := teamRuns(ctx, db, teamID, at-14*24*3600*1000, at)
	return float64(f) / 14, err
}

// startPilot starts trying next generation c on the trial team; ok is
// false when it is not tried (why) and is to be installed as before.
func (s *Service) startPilot(ctx context.Context, c Candidate, channel string) (text string, ok bool, err error) {
	if add, why := s.Additive(ctx, c.Version); !add {
		return why, false, nil
	}
	teamID, name, err := s.PilotTeam(ctx)
	if err != nil {
		return "", false, err
	}
	if teamID == 0 {
		return "没有试用团队", false, nil
	}
	at := s.now().UnixMilli()
	base, err := baseOf(ctx, s.DB, teamID, at)
	if err != nil {
		return "", false, err
	}
	r, err := s.DB.ExecContext(ctx, "INSERT INTO evo_pilot(candidate_id,team_id,from_ver,version,state,base,started_at,ends_at) VALUES(?,?,?,?,'running',?,?,?)",
		c.ID, teamID, s.Version, c.Version, base, at, at+PilotDay.Milliseconds())
	if err != nil {
		return "", false, err
	}
	id, _ := r.LastInsertId()
	s.setScope(teamID)
	if err := s.launchPilot(ctx, id, c.App); err != nil {
		// Not tried: installed as before (told by the upgrade).
		if _, err2 := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET state='failed',why=?,ended_at=?,told=7 WHERE id=?", "试用进程没起来："+err.Error(), s.now().UnixMilli(), id); err2 != nil {
			return "", false, err2
		}
		s.setScope(0)
		return err.Error(), false, nil
	}
	s.tellPilots(ctx)
	_ = channel
	return fmt.Sprintf("下一代 %s 先给「%s」用一天，到 %s；手机、控制台、对话和其他团队还在这一代。满一天没问题再问你全部换。", c.Version, name, time.UnixMilli(at+PilotDay.Milliseconds()).Format("1 月 2 日 15:04")), true, nil
}

// launchPilot starts the trial process of pilot id from app.
func (s *Service) launchPilot(ctx context.Context, id int64, app string) error {
	bin := filepath.Join(app, "Contents", "MacOS", "agentrelay")
	if fi, err := os.Stat(bin); err != nil || !fi.Mode().IsRegular() {
		return errors.New("评测过的那份下一代不见了")
	}
	var pid int
	var err error
	if s.StartPilot != nil {
		pid, err = s.StartPilot(bin, id)
	} else {
		pid, err = s.spawnPilot(bin, id)
	}
	if err != nil {
		return err
	}
	_, err = s.DB.ExecContext(ctx, "UPDATE evo_pilot SET pid=? WHERE id=?", pid, id)
	return err
}

func (s *Service) spawnPilot(bin string, id int64) (int, error) {
	dir := filepath.Join(s.DataDir, "evolve")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return 0, err
	}
	f, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("pilot-%d.log", id)), os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o600)
	if err != nil {
		return 0, err
	}
	defer f.Close()
	cmd := exec.Command(bin, "serve", "--pilot", strconv.FormatInt(id, 10), "--data-dir", s.DataDir)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.Env = append(os.Environ(), "PATH="+s.path())
	// Its own session: it is not a child the background waits for.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return 0, err
	}
	pid := cmd.Process.Pid
	go func() { _ = cmd.Wait() }() // reaped when it exits
	// An old program (no --pilot) exits at once.
	time.Sleep(3 * time.Second)
	if !s.alive(pid) {
		return 0, errors.New("下一代的程序还不会试用")
	}
	return pid, nil
}

func (s *Service) alive(pid int) bool {
	if s.Alive != nil {
		return s.Alive(pid)
	}
	if pid <= 0 || syscall.Kill(pid, 0) != nil {
		return false
	}
	out, err := exec.Command("/bin/ps", "-o", "command=", "-p", strconv.Itoa(pid)).Output()
	return err == nil && strings.Contains(string(out), "--pilot")
}

// endPilot records how pilot id ended and gives the team back here
// (adopt: its process is gone).
func (s *Service) endPilot(ctx context.Context, id int64, state, why string, adopt bool) {
	var teamID int64
	if err := s.DB.QueryRowContext(ctx, "SELECT team_id FROM evo_pilot WHERE id=?", id).Scan(&teamID); err != nil {
		s.logf("pilot %d: %v", id, err)
		return
	}
	if _, err := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET state=?,why=?,ended_at=? WHERE id=? AND state='running'", state, why, s.now().UnixMilli(), id); err != nil {
		s.logf("pilot %d: %v", id, err)
		return
	}
	s.setScope(0)
	if adopt && s.Adopt != nil {
		s.Adopt(ctx, teamID)
	}
	s.tellPilots(ctx)
}

// kill stops the trial process pid (SIGTERM: its dispatches stop and
// become 待核对), waiting at most PilotStopWait before SIGKILL.
func (s *Service) kill(pid int) {
	if s.Kill != nil {
		s.Kill(pid)
		return
	}
	if !s.alive(pid) {
		return
	}
	_ = syscall.Kill(pid, syscall.SIGTERM)
	for end := time.Now().Add(PilotStopWait); time.Now().Before(end); time.Sleep(time.Second) {
		if !s.alive(pid) {
			return
		}
	}
	_ = syscall.Kill(pid, syscall.SIGKILL)
	time.Sleep(time.Second)
}

// StopPilot stops the trial (停止试用, or past the line: auto) and gives
// the team back to this generation. It waits for the process.
func (s *Service) StopPilot(ctx context.Context, why string) (string, error) {
	p, err := s.running(ctx)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "现在没有在试用的下一代。", nil
	}
	s.async(func(ctx context.Context) {
		s.kill(p.pid)
		s.endPilot(ctx, p.ID, "stopped", why, true)
	})
	return "正在停试用：试用进程停下后，「" + p.TeamName + "」回到这一代 " + s.Version + " 接着做，手上那一步先核对、不重派。", nil
}

// async runs f off the caller (a tap must not wait for a process to
// stop); tests make it synchronous.
func (s *Service) async(f func(ctx context.Context)) {
	if s.Sync {
		f(context.Background())
		return
	}
	go f(context.Background())
}

// Again gives the trial one more day (再试一天).
func (s *Service) Again(ctx context.Context) (string, error) {
	p, err := s.running(ctx)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "现在没有在试用的下一代。", nil
	}
	ends := p.Ends
	if now := s.now().UnixMilli(); ends < now {
		ends = now
	}
	ends += PilotDay.Milliseconds()
	if _, err := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET ends_at=?,told=told&~2 WHERE id=?", ends, p.ID); err != nil {
		return "", err
	}
	return "好，再试一天，到 " + time.UnixMilli(ends).Format("1 月 2 日 15:04") + "。", nil
}

// Switch replaces this generation with the one on trial (全部换): the
// trial process stops first, then the installed copy is replaced when the
// tasks under way are done.
func (s *Service) Switch(ctx context.Context, channel string) (string, error) {
	p, err := s.running(ctx)
	if err != nil {
		return "", err
	}
	if p == nil {
		return "现在没有在试用的下一代。", nil
	}
	c, err := s.CandidateOf(ctx, p.Candidate)
	if err != nil {
		return "", err
	}
	if c == nil || !c.AppKept {
		return "", Invalid("试用的那份下一代不见了，没法全部换。")
	}
	if busy, err := s.open(ctx); err != nil || busy {
		if err != nil {
			return "", err
		}
		return "已经在升级或回到上一代了，等它做完。", nil
	}
	s.async(func(ctx context.Context) {
		s.kill(p.pid)
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET state='switched',why='你选了全部换',ended_at=?,told=told|4 WHERE id=? AND state='running'", s.now().UnixMilli(), p.ID); err != nil {
			s.logf("pilot %d: %v", p.ID, err)
			return
		}
		s.setScope(0)
		if s.Adopt != nil {
			s.Adopt(ctx, p.Team) // here until the switch
		}
		if _, err := s.install(ctx, *c, channel, true); err != nil {
			s.logf("pilot %d: switch: %v", p.ID, err)
		}
	})
	return "开始全部换成 " + c.Version + "：先停下试用进程，再等手上的活做完换掉整个 AgentRelay。这一代留着当上一代。换好了手机上告诉你。", nil
}

// FixPilot hands a stopped trial's failures to the evolution team (交给研
// 发修).
func (s *Service) FixPilot(ctx context.Context, id int64, limit float64, envOf func(context.Context, int64) (team.Env, error)) (string, error) {
	p, err := s.pilotOf(ctx, id)
	if err != nil {
		return "", err
	}
	if p == nil || p.State != "stopped" {
		return "这次试用没有停，不用修。", nil
	}
	rows, err := s.DB.QueryContext(ctx, `SELECT r.tool||'：'||r.outcome||' '||r.error FROM team_run r JOIN team_task t ON t.id=r.task_id
 WHERE t.team_id=? AND r.created_at>=? AND r.created_at<? AND (r.outcome IN ('failed','not_sent') OR r.state='unclear') ORDER BY r.id LIMIT 5`, p.Team, p.At, p.Ended)
	if err != nil {
		return "", err
	}
	var what []string
	for rows.Next() {
		var x string
		if rows.Scan(&x) == nil {
			what = append(what, strings.TrimSpace(x))
		}
	}
	rows.Close()
	title := fmt.Sprintf("修下一代试用期间的故障（%d 次）：%s", p.Failures, strings.Join(what, "；"))
	out, _, err := team.HandEvoFix(ctx, s.DB, fmt.Sprintf("evo-pilot-%d", id), title, fmt.Sprintf("试用 · 下一代 %s · 「%s」", p.Version, p.TeamName), limit, envOf, s.now())
	return out, err
}

// checkPilot watches the trial: its process gone (stopped), failures past
// the line (stopped by itself), the day over (the owner asked once).
func (s *Service) checkPilot(ctx context.Context) error {
	p, err := s.running(ctx)
	if err != nil || p == nil {
		return err
	}
	switch {
	case !p.Alive:
		s.endPilot(ctx, p.ID, "stopped", "试用进程自己退出了", true)
	case float64(p.Failures) >= p.Line():
		s.kill(p.pid)
		s.endPilot(ctx, p.ID, "stopped", fmt.Sprintf("试用 %.0f 小时里故障 %d 次，平时每天 %.1f 次", float64(s.now().UnixMilli()-p.At)/3600000, p.Failures, p.Base), true)
	default:
		s.tellPilots(ctx)
	}
	return nil
}

// startPilots settles the trial at start: this generation is the one
// tried (switched), another took over (stopped), or the same one restarted
// and its trial process is gone (started again).
func (s *Service) startPilots(ctx context.Context) error {
	p, err := s.running(ctx)
	if err != nil || p == nil {
		return err
	}
	cur := strings.TrimSuffix(s.Version, "-dirty")
	switch {
	case cur == p.Version:
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET state='switched',why='全部换成了下一代',ended_at=?,told=told|4 WHERE id=?", s.now().UnixMilli(), p.ID); err != nil {
			return err
		}
		s.setScope(0)
	case cur != p.From:
		s.endPilot(ctx, p.ID, "stopped", "换了一代（"+cur+"），试用结束", false)
	case !p.Alive:
		c, err := s.CandidateOf(ctx, p.Candidate)
		if err != nil {
			return err
		}
		if c == nil || !c.AppKept {
			s.endPilot(ctx, p.ID, "stopped", "试用的那份下一代不见了", true)
			return nil
		}
		if err := s.launchPilot(ctx, p.ID, c.App); err != nil {
			s.endPilot(ctx, p.ID, "stopped", "重启后试用进程没起来："+err.Error(), true)
		}
	}
	return nil
}

// tellPilots tells what the owner has not been told: a trial started (1),
// its day over (2), stopped (3).
func (s *Service) tellPilots(ctx context.Context) {
	ps, err := s.pilots(ctx, "p.told<>7")
	if err != nil {
		s.logf("pilots to tell: %v", err)
		return
	}
	now := s.now().UnixMilli()
	for _, p := range ps {
		var bit, kind int
		switch {
		case p.State == "running" && p.told&1 == 0:
			bit, kind = 1, 1
		case p.State == "running" && p.told&2 == 0 && now >= p.Ends:
			bit, kind = 2, 2
		case p.State == "stopped" && p.told&4 == 0:
			bit, kind = 7, 3
		case p.State != "running" && p.State != "stopped" && p.State != "failed":
			bit = 7
		}
		if bit == 0 {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_pilot SET told=told|? WHERE id=?", bit, p.ID); err != nil {
			s.logf("pilot %d: %v", p.ID, err)
			continue
		}
		if kind > 0 && s.NotifyPilot != nil {
			s.NotifyPilot(ctx, p, kind)
		}
	}
}

// PilotText is the phone card of trial p (kind as NotifyPilot): the title
// and the body.
func PilotText(p Pilot, kind int) (string, string) {
	head := "AgentRelay · " + p.From + " → " + p.Version
	switch kind {
	case 1:
		return "下一代开始试用", fmt.Sprintf("%s\n先给「%s」用一天，到 %s。\n手机、控制台、对话和其他团队还在这一代。\n一天里故障比平时每天（%.1f 次）多 %d 次以上就自动停试用。满一天没问题再问你全部换。",
			head, p.TeamName, time.UnixMilli(p.Ends).Format("1 月 2 日 15:04"), p.Base, Extra)
	case 2:
		return "试用一天没问题，可以全部换", fmt.Sprintf("%s\n「%s」用了 %.0f 小时：故障 %d 次（平时每天 %.1f 次），派活 %d 次。\n全部换要等手上的活做完；这一代留着当上一代。",
			head, p.TeamName, float64(time.Now().UnixMilli()-p.At)/3600000, p.Failures, p.Base, p.Runs)
	}
	return "试用停了", fmt.Sprintf("AgentRelay · %s 试用\n%s。\n「%s」回到 %s 接着做，手上那一步先核对、不重派。故障记录留着，下一周的信号里会有。", p.Version, p.Why, p.TeamName, p.From)
}
