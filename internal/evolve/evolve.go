// Package evolve is the generations of AgentRelay itself (v7 第 9 步, 需求
// 87、88, 13h-evolve): which version runs now and which ran before, an
// upgrade to the latest main the owner taps (built and tested in a copy of
// main, then installed when the tasks under way are done), going back a
// generation the owner taps, and going back by itself when failures
// clearly went up right after an upgrade. Both run in a detached script:
// the background stops (after its tasks) and the new copy starts it again.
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
	"strings"
	"syscall"
	"time"

	"agentrelay/internal/team"
)

// Watch is how long after an upgrade failures are watched (主人定: 2 小时).
const Watch = 2 * time.Hour

// Extra is how many more failures than the previous generation's
// average over Watch make it go back by itself (主人定: 3).
const Extra = 3

// App is where AgentRelay is installed.
const App = "/Applications/AgentRelay.app"

// Gen is one generation.
type Gen struct {
	Version  string  `json:"version"`
	At       int64   `json:"at"`
	Backup   bool    `json:"backup"`
	Failures int     `json:"failures"`
	Hours    float64 `json:"hours"`
}

// Event is an upgrade or a going back.
type Event struct {
	ID      int64  `json:"id"`
	Kind    string `json:"kind"` // upgrade, rollback, auto_rollback
	From    string `json:"from"`
	To      string `json:"to"`
	State   string `json:"state"` // started, done, failed
	Why     string `json:"why"`
	Problem string `json:"problem"`
	At      int64  `json:"at"`
}

// Service is the generations of this install.
type Service struct {
	DB      *sql.DB
	DataDir string
	Version string // this program's
	// Repo is the AgentRelay source to build from ("" : no upgrade).
	Repo func(context.Context) string
	// Path is the owner's login PATH (go, git, swiftc).
	Path   func() string
	Logf   func(string, ...any)
	Now    func() time.Time
	Notify func(context.Context, Event)
	// NotifyCandidate tells how a next generation's replay ended.
	NotifyCandidate func(context.Context, Candidate)
	// Run starts a detached script (tests replace it).
	Run func(script, log string) error
	// RunNext runs the next generation's `agentrelay replay` (tests
	// replace it).
	RunNext func(ctx context.Context, bin, db, in, out string) error
	// View is this generation's view of the gates (tests replace it;
	// team.ViewGates otherwise).
	View func(ctx context.Context, db *sql.DB, refs []team.GateRef) []team.GateView
	// 试用 (第三段): Adopt gives the trial team back to this generation's
	// team runner; NotifyPilot tells the phone (kind 1 started, 2 the day
	// is over, 3 stopped). Tests replace Migrations (is main at commit
	// additive), StartPilot (start the trial process), Alive and Kill.
	Adopt       func(ctx context.Context, teamID int64)
	NotifyPilot func(ctx context.Context, p Pilot, kind int)
	Migrations  func(commit string) (bool, string)
	StartPilot  func(bin string, id int64) (int, error)
	Alive       func(pid int) bool
	Kill        func(pid int)
	// Sync makes 停止试用 and 全部换 wait for the trial process (tests).
	Sync bool

	pilot pilotState
}

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

func (s *Service) logf(f string, a ...any) {
	if s.Logf != nil {
		s.Logf("evolve: "+f, a...)
	}
}

// Dir is where the kept generations are.
func (s *Service) Dir() string { return filepath.Join(s.DataDir, "generations") }

func (s *Service) backupOf(v string) string { return filepath.Join(s.Dir(), safe(v), "AgentRelay.app") }

var unsafeRE = regexp.MustCompile(`[^A-Za-z0-9._-]`)

func safe(v string) string { return unsafeRE.ReplaceAllString(v, "_") }

// Start records this generation (once), the backups the install left, and
// how the upgrades or goings back under way ended; the ones done or
// failed are told.
func (s *Service) Start(ctx context.Context) error {
	if s.Version == "" || s.Version == "dev" {
		return nil
	}
	at := s.now().UnixMilli()
	if _, err := s.DB.ExecContext(ctx, "INSERT OR IGNORE INTO generation(version,first_at) VALUES(?,?)", s.Version, at); err != nil {
		return err
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT version FROM generation")
	if err != nil {
		return err
	}
	var vs []string
	for rows.Next() {
		var v string
		if rows.Scan(&v) == nil {
			vs = append(vs, v)
		}
	}
	rows.Close()
	for _, v := range vs {
		b := ""
		if fi, err := os.Stat(filepath.Join(s.backupOf(v), "Contents", "MacOS", "agentrelay")); err == nil && fi.Mode().IsRegular() {
			b = s.backupOf(v)
		}
		if _, err := s.DB.ExecContext(ctx, "UPDATE generation SET backup=? WHERE version=?", b, v); err != nil {
			return err
		}
	}
	evs, err := s.events(ctx, "state='started'")
	if err != nil {
		return err
	}
	for _, e := range evs {
		state, problem := "", ""
		switch {
		case e.From != s.Version:
			state = "done"
		default:
			if b, err := os.ReadFile(s.resultOf(e.ID)); err == nil {
				state, problem = "failed", strings.TrimSpace(string(b))
			} else if s.now().UnixMilli()-e.At > int64(2*time.Hour/time.Millisecond) {
				state, problem = "failed", "两个小时还没换成，可能是手上的活一直没做完，或者打包没成功。日志在数据目录 evolve/ 里。"
			}
		}
		if state == "" {
			continue
		}
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_event SET state=?,to_ver=CASE WHEN ?='done' THEN ? ELSE to_ver END,problem=? WHERE id=?", state, state, s.Version, problem, e.ID); err != nil {
			return err
		}
	}
	if err := s.Recover(ctx); err != nil {
		return err
	}
	if err := s.startPilots(ctx); err != nil {
		return err
	}
	s.tellCandidates(ctx)
	return s.tell(ctx)
}

func (s *Service) tell(ctx context.Context) error {
	evs, err := s.events(ctx, "state<>'started' AND notified=0")
	if err != nil {
		return err
	}
	for _, e := range evs {
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_event SET notified=1 WHERE id=?", e.ID); err != nil {
			return err
		}
		if s.Notify != nil {
			s.Notify(ctx, e)
		}
	}
	return nil
}

func (s *Service) events(ctx context.Context, where string, args ...any) ([]Event, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT id,kind,from_ver,to_ver,state,why,problem,at FROM evo_event WHERE "+where+" ORDER BY id DESC LIMIT 20", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Event{}
	for rows.Next() {
		var e Event
		if err := rows.Scan(&e.ID, &e.Kind, &e.From, &e.To, &e.State, &e.Why, &e.Problem, &e.At); err != nil {
			return nil, err
		}
		out = append(out, e)
	}
	return out, rows.Err()
}

func (s *Service) resultOf(id int64) string {
	return filepath.Join(s.DataDir, "evolve", fmt.Sprintf("event-%d.failed", id))
}

func failuresBetween(ctx context.Context, db *sql.DB, from, to int64) (int, error) {
	var n int
	err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_run WHERE (outcome IN ('failed','not_sent') OR state='unclear') AND created_at>=? AND created_at<?", from, to).Scan(&n)
	return n, err
}

// Gens are the generations, newest first, with failures while each ran.
func (s *Service) Gens(ctx context.Context) ([]Gen, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT version,first_at,backup FROM generation ORDER BY first_at DESC LIMIT 10")
	if err != nil {
		return nil, err
	}
	var out []Gen
	for rows.Next() {
		var g Gen
		var b string
		if err := rows.Scan(&g.Version, &g.At, &b); err != nil {
			rows.Close()
			return nil, err
		}
		g.Backup = b != ""
		out = append(out, g)
	}
	rows.Close()
	end := s.now().UnixMilli()
	for i := range out {
		to := end
		if i > 0 {
			to = out[i-1].At
		}
		n, err := failuresBetween(ctx, s.DB, out[i].At, to)
		if err != nil {
			return nil, err
		}
		out[i].Failures, out[i].Hours = n, float64(to-out[i].At)/3600000
	}
	if out == nil {
		out = []Gen{}
	}
	return out, nil
}

// Events are the recent upgrades and goings back.
func (s *Service) Events(ctx context.Context) ([]Event, error) {
	return s.events(ctx, "1=1")
}

// Previous is the generation before this one that can be gone back to.
func (s *Service) Previous(ctx context.Context) (Gen, bool, error) {
	gs, err := s.Gens(ctx)
	if err != nil {
		return Gen{}, false, err
	}
	for _, g := range gs {
		if g.Version != s.Version && g.Backup {
			return g, true, nil
		}
	}
	return Gen{}, false, nil
}

// Ahead is how many commits main is ahead of this generation in the
// AgentRelay source (fetched first when fetch), and main's short commit.
func (s *Service) Ahead(ctx context.Context, fetch bool) (int, string, error) {
	repo := ""
	if s.Repo != nil {
		repo = s.Repo(ctx)
	}
	if repo == "" {
		return 0, "", errors.New("evolve: no AgentRelay source")
	}
	git := func(args ...string) (string, error) {
		c, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(c, "git", append([]string{"-C", repo, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "PATH="+s.path())
		out, err := cmd.Output()
		return strings.TrimSpace(string(out)), err
	}
	if fetch {
		if _, err := git("fetch", "--quiet", "--no-tags", "origin", "main"); err != nil {
			s.logf("fetch: %v", err)
		}
	}
	main, err := git("rev-parse", "--short=7", "refs/remotes/origin/main")
	if err != nil {
		return 0, "", err
	}
	cur := strings.TrimSuffix(s.Version, "-dirty")
	n, err := git("rev-list", "--count", cur+"..refs/remotes/origin/main")
	if err != nil {
		return 0, main, err
	}
	var c int
	fmt.Sscanf(n, "%d", &c)
	return c, main, nil
}

func (s *Service) path() string {
	p := "/usr/bin:/bin:/usr/sbin:/sbin"
	if s.Path != nil && s.Path() != "" {
		p = s.Path()
	}
	return p
}

// Invalid is a refusal the owner can read.
type Invalid string

func (e Invalid) Error() string { return string(e) }

func (s *Service) open(ctx context.Context) (bool, error) {
	var n int
	err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM evo_event WHERE state='started'").Scan(&n)
	return n > 0, err
}

// Upgrade installs the next generation the replay passed, the very copy
// that was replayed, when the tasks under way are done (a detached
// script). force is the owner's 仍然升级 on the Mac: one with a regression
// or whose replay did not finish. Without a next generation it builds the
// latest main in a copy, tests it and installs it (no replay).
func (s *Service) Upgrade(ctx context.Context, channel string, force bool) (string, error) {
	if busy, err := s.open(ctx); err != nil || busy {
		if err != nil {
			return "", err
		}
		return "已经在升级或回到上一代了，等它做完。", nil
	}
	c, err := s.Latest(ctx)
	if err != nil {
		return "", err
	}
	if c != nil && c.Version != strings.TrimSuffix(s.Version, "-dirty") {
		switch {
		case c.State == "building" || c.State == "built" || c.State == "replaying":
			return "下一代 " + c.Version + " 还在打包或评测，做完了手机上告诉你。", nil
		case c.State == "regressed" && !force:
			return "", Invalid(fmt.Sprintf("下一代 %s 回放有 %d 处退步，没有找你升级。要升级，在电脑「进化」里点「仍然升级」。", c.Version, c.Down))
		case c.State == "failed" && c.App != "" && !force:
			return "", Invalid("下一代 " + c.Version + " 没评成：" + c.Problem + " 要升级，在电脑「进化」里点「仍然升级」。")
		case c.State == "passed" || c.App != "":
			// 先给一个团队试用一天: not when main changes existing tables
			// or the next generation cannot (installed as before).
			if p, err := s.running(ctx); err != nil {
				return "", err
			} else if p != nil {
				return "下一代 " + p.Version + " 正在给「" + p.TeamName + "」试用，满一天再问你全部换。", nil
			}
			if force && c.State != "passed" {
				if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET decided='force' WHERE id=?", c.ID); err != nil {
					return "", err
				}
			}
			text, tried, err := s.startPilot(ctx, *c, channel)
			if err != nil || tried {
				return text, err
			}
			out, err := s.install(ctx, *c, channel, force)
			if err == nil && text != "" {
				out = "这次不试用（" + text + "），直接换。" + out
			}
			return out, err
		}
	}
	ahead, main, err := s.Ahead(ctx, true)
	if err != nil {
		return "", Invalid("找不到 AgentRelay 的源码或者 main，没法升级。")
	}
	if ahead == 0 {
		return "main 上没有比这一代新的提交，不用升级。", nil
	}
	repo := s.Repo(ctx)
	id, err := s.record(ctx, "upgrade", main, fmt.Sprintf("main 比这一代新 %d 个提交（没有回放评测）", ahead), channel)
	if err != nil {
		return "", err
	}
	if err := s.launch(id, upgradeScript(repo, s.DataDir, s.Version, id)); err != nil {
		s.fail(ctx, id, "没能开始："+err.Error())
		return "", err
	}
	return fmt.Sprintf("开始升级到 %s：在 main 的副本里跑测试、打包，过了就等手上的活做完再换。这次没有回放评测。你正在用的工作区不动。换好了手机上告诉你。", main), nil
}

// install puts next generation c in place of this one.
func (s *Service) install(ctx context.Context, c Candidate, channel string, force bool) (string, error) {
	if fi, err := os.Stat(filepath.Join(c.App, "Contents", "MacOS", "agentrelay")); err != nil || !fi.Mode().IsRegular() {
		return "", Invalid("评测过的那份下一代不见了，等下次改进做完再打一份。")
	}
	why := fmt.Sprintf("回放评测过的下一代：进步 %d，持平 %d，退步 %d", c.Up, c.Same, c.Down)
	switch {
	case len(c.Gates) == 0 && c.State == "passed":
		why = "还没有考题，这次没有回放"
	case c.State == "failed":
		why = "评测没做成，你选了仍然升级"
	case c.State == "regressed":
		why += "，你选了仍然升级"
	}
	if force && c.State != "passed" {
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET decided='force' WHERE id=?", c.ID); err != nil {
			return "", err
		}
	}
	id, err := s.record(ctx, "upgrade", c.Version, why, channel)
	if err != nil {
		return "", err
	}
	if err := s.launch(id, swapScript(c.App, s.DataDir, s.Version, id, "评测过的那份下一代不见了")); err != nil {
		s.fail(ctx, id, "没能开始："+err.Error())
		return "", err
	}
	return "开始升级到 " + c.Version + "：装的就是评测过的这一份，等手上的活做完再换。上一代留着。换好了手机上告诉你。", nil
}

// Back goes back to the previous generation (auto: by itself, why).
func (s *Service) Back(ctx context.Context, channel, why string, auto bool) (string, error) {
	if busy, err := s.open(ctx); err != nil || busy {
		if err != nil {
			return "", err
		}
		return "已经在升级或回到上一代了，等它做完。", nil
	}
	g, ok, err := s.Previous(ctx)
	if err != nil {
		return "", err
	}
	if !ok {
		return "没有留着的上一代，回不去。以后每次升级都会把换下来的那一代留一份。", nil
	}
	kind := "rollback"
	if auto {
		kind = "auto_rollback"
	}
	id, err := s.record(ctx, kind, g.Version, why, channel)
	if err != nil {
		return "", err
	}
	if err := s.launch(id, swapScript(s.backupOf(g.Version), s.DataDir, s.Version, id, "留着的上一代不见了")); err != nil {
		s.fail(ctx, id, "没能开始："+err.Error())
		return "", err
	}
	return "开始回到上一代 " + g.Version + "：等手上的活做完就换，换好了手机上告诉你。", nil
}

func (s *Service) record(ctx context.Context, kind, to, why, channel string) (int64, error) {
	r, err := s.DB.ExecContext(ctx, "INSERT INTO evo_event(kind,from_ver,to_ver,state,why,channel,at) VALUES(?,?,?,'started',?,?,?)", kind, s.Version, to, why, channel, s.now().UnixMilli())
	if err != nil {
		return 0, err
	}
	return r.LastInsertId()
}

func (s *Service) fail(ctx context.Context, id int64, why string) {
	if _, err := s.DB.ExecContext(ctx, "UPDATE evo_event SET state='failed',problem=? WHERE id=?", why, id); err != nil {
		s.logf("event %d: %v", id, err)
	}
	_ = s.tell(ctx)
}

func (s *Service) launch(id int64, script string) error {
	_ = os.Remove(s.resultOf(id))
	return s.launchAs(fmt.Sprintf("event-%d.log", id), script)
}

// launchAs starts script detached, its output in the log named name.
func (s *Service) launchAs(name, script string) error {
	dir := filepath.Join(s.DataDir, "evolve")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	log := filepath.Join(dir, name)
	if s.Run != nil {
		return s.Run(script, log)
	}
	f, err := os.OpenFile(log, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	defer f.Close()
	cmd := exec.Command("/bin/bash", "-c", script)
	cmd.Stdout, cmd.Stderr = f, f
	cmd.Env = append(os.Environ(), "PATH="+s.path())
	// Its own session: it outlives the background it stops.
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if err := cmd.Start(); err != nil {
		return err
	}
	return cmd.Process.Release()
}

func q(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// keepScript saves the installed copy as its generation and drops all but
// the newest two (scripts/build-app.sh does the same when it installs).
func keepScript(data, cur string) string {
	gen := filepath.Join(data, "generations")
	return fmt.Sprintf(`gen=%s
mkdir -p "$gen"
if [ -d %s ]; then
	rm -rf "$gen/"%s
	mkdir -p "$gen/"%s
	ditto %s "$gen/"%s/AgentRelay.app
fi
ls -1t "$gen" | tail -n +3 | while IFS= read -r old; do rm -rf "$gen/$old"; done
`, q(gen), q(App), q(safe(cur)), q(safe(cur)), q(App), q(safe(cur)))
}

func failLine(data string, id int64) string {
	return fmt.Sprintf(`fail() { mkdir -p %s; printf '%%s\n' "$1" > %s; echo "failed: $1"; exit 1; }
`, q(filepath.Join(data, "evolve")), q(filepath.Join(data, "evolve", fmt.Sprintf("event-%d.failed", id))))
}

func upgradeScript(repo, data, cur string, id int64) string {
	wt := filepath.Join(data, "evolve", fmt.Sprintf("build-%d", id))
	return "set -uo pipefail\n" + failLine(data, id) + fmt.Sprintf(`repo=%s
wt=%s
cd "$repo" || fail "找不到 AgentRelay 的源码"
git -c core.hooksPath=/dev/null fetch --quiet --no-tags origin main || git -c core.hooksPath=/dev/null fetch --quiet --no-tags origin main || fail "拉不到最新的 main（网络或权限）"
rm -rf "$wt"; git worktree prune
git worktree add --quiet --detach "$wt" refs/remotes/origin/main || fail "没能导出 main 的副本"
cleanup() { cd "$repo" && git worktree remove --force "$wt" >/dev/null 2>&1; }
trap cleanup EXIT
cd "$wt"
`, q(repo), q(wt)) + testPart(filepath.Join(data, "evolve", fmt.Sprintf("event-%d.test.log", id)), "没有升级") + `scripts/build-app.sh --install || fail "打包或安装没成功"
echo "done $(date +%H:%M:%S)"
`
}

// swapScript puts app (a kept generation or a next one) in place of the
// installed copy, which is kept first; missing is the failure when app is
// gone.
func swapScript(app, data, cur string, id int64, missing string) string {
	return "set -uo pipefail\n" + failLine(data, id) + fmt.Sprintf(`src=%s
[ -x "$src/Contents/MacOS/agentrelay" ] || fail %s
`, q(app), q(missing)) + `tmp=$(mktemp -d)
ditto "$src" "$tmp/AgentRelay.app" || fail "没能复制要换上的那一代"
` + keepScript(data, cur) + pilotStopScript + fmt.Sprintf(`rc=0
%s/Contents/MacOS/agentrelay stop || rc=$?
[ "$rc" = 130 ] && fail "停后台的时候取消了，什么都没换"
pkill -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' || true
for _ in $(seq 20); do pgrep -f 'AgentRelay\.app/Contents/MacOS/AgentRelayApp' >/dev/null || break; sleep 0.5; done
rm -rf %s
ditto "$tmp/AgentRelay.app" %s || fail "没能换上"
rm -rf "$tmp"
open %s
echo "done $(date +%%H:%%M:%%S)"
`, q(App), q(App), q(App), q(App))
}

// Check goes back by itself when, within Watch after this generation
// started, failures are Extra or more above the previous generation's
// average over Watch. Once per generation.
func (s *Service) Check(ctx context.Context) error {
	if err := s.checkPilot(ctx); err != nil {
		return err
	}
	gs, err := s.Gens(ctx)
	if err != nil || len(gs) < 2 || gs[0].Version != s.Version {
		return err
	}
	cur, prev := gs[0], gs[1]
	now := s.now().UnixMilli()
	if now-cur.At > int64(Watch/time.Millisecond) || !prev.Backup || prev.Hours <= 0 {
		return nil
	}
	var done int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM evo_event WHERE kind='auto_rollback' AND from_ver=?", s.Version).Scan(&done); err != nil || done > 0 {
		return err
	}
	base := float64(prev.Failures) / prev.Hours * Watch.Hours()
	if float64(cur.Failures) < base+Extra {
		return nil
	}
	why := fmt.Sprintf("升级后 %.0f 分钟里故障 %d 次，上一代 %s 每 2 小时平均 %.1f 次", float64(now-cur.At)/60000, cur.Failures, prev.Version, base)
	_, err = s.Back(ctx, "auto", why, true)
	return err
}

// EventText is an event's phone card: title and body.
func EventText(e Event) (string, string) {
	switch {
	case e.State == "failed":
		what := map[string]string{"upgrade": "升级", "rollback": "回到上一代", "auto_rollback": "自动回到上一代"}[e.Kind]
		return what + "没成功", "AgentRelay · " + e.From + "\n" + e.Problem + "\n还在用 " + e.From + "，手上的活照常做。"
	case e.Kind == "upgrade":
		return "升级好了", "AgentRelay · " + e.From + " → " + e.To + "\n" + e.Why + "。测试都过了。上一代留着，出问题在「进化」里点「回到上一代」。"
	case e.Kind == "auto_rollback":
		return "自动回到了上一代", "AgentRelay · " + e.From + " → " + e.To + "\n" + e.Why + "。\n已经回到 " + e.To + "，手上的活照常做。出问题的记录留着，下一周的信号里会有。"
	}
	return "回到了上一代", "AgentRelay · " + e.From + " → " + e.To + "\n上一代留着，要再升级在「进化」里点。"
}

// pilotStopScript stops a trial process still running (先给一个团队试用一
// 天) before the installed copy is replaced.
const pilotStopScript = `pkill -TERM -f 'agentrelay serve --pilot' || true
for _ in $(seq 90); do pgrep -f 'agentrelay serve --pilot' >/dev/null || break; sleep 1; done
pkill -KILL -f 'agentrelay serve --pilot' || true
`
