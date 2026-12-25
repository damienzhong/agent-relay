package evolve

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"agentrelay/internal/store"
	"agentrelay/internal/team"
)

// 自我进化第二段：回放评测 (13i-replay): when improvements handed to the
// evolution team are done, AgentRelay builds the next generation from main
// in a copy (tests, then the App, not installed), replays the exams' gates
// with it against this generation, and only then asks the owner to
// upgrade; upgrading installs that very copy. With a regression it does
// not ask: the owner hands it back (交给研发修) or, on the Mac only,
// upgrades anyway (仍然升级).

// BuildLimit is how long building a next generation may take.
const BuildLimit = 3 * time.Hour

// Candidate is a next generation.
type Candidate struct {
	ID      int64             `json:"id"`
	From    string            `json:"from"`
	Version string            `json:"version"`
	State   string            `json:"state"` // building, built, replaying, passed, regressed, failed
	Problem string            `json:"problem,omitempty"`
	App     string            `json:"-"`
	AppKept bool              `json:"app_kept"` // the built App is kept (it can be installed)
	Items   []team.EvoItem    `json:"items"`
	Gates   []team.GateResult `json:"gates"`
	Up      int               `json:"up"`
	Same    int               `json:"same"`
	Down    int               `json:"down"`
	Skipped int               `json:"skipped"`
	Credits float64           `json:"credits"`
	Decided string            `json:"decided,omitempty"`
	FixTask int64             `json:"fix_task,omitempty"`
	FixCode string            `json:"fix_code,omitempty"`
	At      int64             `json:"at"`
	Ended   int64             `json:"ended_at"`
	ids     []int64           // the items' ids
}

const candidateCols = "id,from_ver,version,state,problem,app,items,gates,up,same,down,skipped,credits,decided,fix_task,started_at,ended_at"

func (s *Service) candidates(ctx context.Context, where string, args ...any) ([]Candidate, error) {
	rows, err := s.DB.QueryContext(ctx, "SELECT "+candidateCols+" FROM evo_candidate WHERE "+where+" ORDER BY id DESC LIMIT 10", args...)
	if err != nil {
		return nil, err
	}
	var out []Candidate
	for rows.Next() {
		var c Candidate
		var items, gates string
		if err := rows.Scan(&c.ID, &c.From, &c.Version, &c.State, &c.Problem, &c.App, &items, &gates, &c.Up, &c.Same, &c.Down, &c.Skipped, &c.Credits, &c.Decided, &c.FixTask, &c.At, &c.Ended); err != nil {
			rows.Close()
			return nil, err
		}
		_ = json.Unmarshal([]byte(items), &c.ids)
		_ = json.Unmarshal([]byte(gates), &c.Gates)
		if c.Gates == nil {
			c.Gates = []team.GateResult{}
		}
		if c.FixTask > 0 {
			c.FixCode = team.Code(c.FixTask)
		}
		c.AppKept = c.App != ""
		out = append(out, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for i := range out {
		out[i].Items = []team.EvoItem{}
		for _, id := range out[i].ids {
			var it team.EvoItem
			err := s.DB.QueryRowContext(ctx, "SELECT id,plan_id,title,source,size,state,task_id FROM evo_item WHERE id=?", id).Scan(&it.ID, &it.Plan, &it.Title, &it.Source, &it.Size, &it.State, &it.Task)
			if errors.Is(err, sql.ErrNoRows) {
				continue
			}
			if err != nil {
				return nil, err
			}
			it.Code = team.Code(it.Task)
			out[i].Items = append(out[i].Items, it)
		}
	}
	return out, nil
}

// Latest is the newest next generation (nil: none).
func (s *Service) Latest(ctx context.Context) (*Candidate, error) {
	cs, err := s.candidates(ctx, "1=1")
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	return &cs[0], nil
}

// CandidateOf is next generation id (nil: none).
func (s *Service) CandidateOf(ctx context.Context, id int64) (*Candidate, error) {
	cs, err := s.candidates(ctx, "id=?", id)
	if err != nil || len(cs) == 0 {
		return nil, err
	}
	return &cs[0], nil
}

func (s *Service) candidateDir(id int64) string {
	return filepath.Join(s.DataDir, "evolve", fmt.Sprintf("candidate-%d", id))
}

func (s *Service) builtMark(id int64) string {
	return filepath.Join(s.DataDir, "evolve", fmt.Sprintf("candidate-%d.built", id))
}

func (s *Service) failedMark(id int64) string {
	return filepath.Join(s.DataDir, "evolve", fmt.Sprintf("candidate-%d.failed", id))
}

// Build starts building the next generation from main when improvements
// handed over are done and not in one yet, and none is being built or
// replayed. It says what it did ("" when nothing).
func (s *Service) Build(ctx context.Context) (string, error) {
	if s.Version == "" || s.Version == "dev" {
		return "", nil
	}
	rows, err := s.DB.QueryContext(ctx, "SELECT id FROM evo_item WHERE state='handed' AND done_told=1 AND candidate_id=0 ORDER BY id")
	if err != nil {
		return "", err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if rows.Scan(&id) == nil {
			ids = append(ids, id)
		}
	}
	rows.Close()
	if len(ids) == 0 {
		return "", nil
	}
	var open int
	if err := s.DB.QueryRowContext(ctx, "SELECT COUNT(*) FROM evo_candidate WHERE state IN ('building','built','replaying')").Scan(&open); err != nil || open > 0 {
		return "", err
	}
	if busy, err := s.open(ctx); err != nil || busy {
		return "", err
	}
	ahead, main, err := s.Ahead(ctx, true)
	if err != nil {
		return "", err
	}
	if ahead == 0 {
		return "", nil // not merged yet: the next pass looks again
	}
	repo := s.Repo(ctx)
	js, _ := json.Marshal(ids)
	r, err := s.DB.ExecContext(ctx, "INSERT INTO evo_candidate(from_ver,version,state,items,started_at) VALUES(?,?,'building',?,?)", s.Version, main, string(js), s.now().UnixMilli())
	if err != nil {
		return "", err
	}
	id, _ := r.LastInsertId()
	for _, it := range ids {
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_item SET candidate_id=? WHERE id=? AND candidate_id=0", id, it); err != nil {
			return "", err
		}
	}
	_ = os.Remove(s.builtMark(id))
	_ = os.Remove(s.failedMark(id))
	if err := s.launchAs(fmt.Sprintf("candidate-%d.log", id), buildScript(repo, s.DataDir, main, id)); err != nil {
		s.endCandidate(ctx, id, "failed", "没能开始打包："+err.Error())
		return "", err
	}
	return fmt.Sprintf("开始打下一代 %s：在 main 的副本里跑测试、打包（不装），再拿考题回放。", main), nil
}

func (s *Service) endCandidate(ctx context.Context, id int64, state, problem string) {
	if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state=?,problem=?,ended_at=? WHERE id=?", state, problem, s.now().UnixMilli(), id); err != nil {
		s.logf("candidate %d: %v", id, err)
	}
	s.tellCandidates(ctx)
}

// Poll reads how the builds under way ended; the ones built are the
// next generations to replay (a replay a previous process left is
// replayed again).
func (s *Service) Poll(ctx context.Context) ([]Candidate, error) {
	cs, err := s.candidates(ctx, "state='building'")
	if err != nil {
		return nil, err
	}
	for _, c := range cs {
		app := filepath.Join(s.candidateDir(c.ID), "AgentRelay.app")
		if _, err := os.Stat(s.builtMark(c.ID)); err == nil {
			if _, err := os.Stat(filepath.Join(app, "Contents", "MacOS", "agentrelay")); err != nil {
				s.endCandidate(ctx, c.ID, "failed", "打包说好了，可是找不到打好的 App。")
				continue
			}
			if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state='built',app=? WHERE id=? AND state='building'", app, c.ID); err != nil {
				return nil, err
			}
			continue
		}
		if b, err := os.ReadFile(s.failedMark(c.ID)); err == nil {
			s.endCandidate(ctx, c.ID, "failed", strings.TrimSpace(string(b)))
			continue
		}
		if s.now().UnixMilli()-c.At > BuildLimit.Milliseconds() {
			s.endCandidate(ctx, c.ID, "failed", "三个小时还没打好，日志在数据目录 evolve/ 里。")
		}
	}
	return s.candidates(ctx, "state='built'")
}

// Recover sets the replays a previous process left back to built.
func (s *Service) Recover(ctx context.Context) error {
	_, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state='built' WHERE state='replaying'")
	return err
}

// Judge runs the judging turn of next generation id (read-only, a new
// session) by the evolution team's QA member, whose prompt is built from
// the team and the member; busy: the member is on something else, try
// again later.
type Judge func(ctx context.Context, id int64, prompt func(t team.Team, m team.Member) string) (e team.Ended, busy bool)

// ErrBusy: the replay waits (the judge was busy).
var ErrBusy = errors.New("evolve: the judge is busy")

// Replay replays the exams' gates with next generation c against this
// one and records how it went; limit is the month's credits.
func (s *Service) Replay(ctx context.Context, c Candidate, judge Judge, limit float64) error {
	r, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state='replaying' WHERE id=? AND state='built'", c.ID)
	if err != nil {
		return err
	}
	if n, _ := r.RowsAffected(); n == 0 {
		return nil
	}
	rs, credits, sid, problem, err := s.replay(ctx, c, judge, limit)
	if errors.Is(err, ErrBusy) {
		_, err = s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state='built' WHERE id=?", c.ID)
		return err
	}
	if err != nil {
		problem = "评测没做成：" + err.Error()
	}
	up, same, down, skip := team.Tally(rs)
	state := "passed"
	switch {
	case problem != "":
		state = "failed"
	case down > 0:
		state = "regressed"
	}
	js, _ := json.Marshal(rs)
	if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET state=?,problem=?,gates=?,up=?,same=?,down=?,skipped=?,credits=credits+?,session_id=?,ended_at=? WHERE id=?",
		state, problem, string(js), up, same, down, skip, credits, sid, s.now().UnixMilli(), c.ID); err != nil {
		return err
	}
	s.tellCandidates(ctx)
	return nil
}

func (s *Service) replay(ctx context.Context, c Candidate, judge Judge, limit float64) (rs []team.GateResult, credits float64, sid, problem string, err error) {
	gates, err := team.ReplayGates(ctx, s.DB, team.MaxGates)
	if err != nil {
		return nil, 0, "", "", err
	}
	if len(gates) == 0 {
		return []team.GateResult{}, 0, "", "", nil
	}
	dir := filepath.Join(s.DataDir, "evolve", fmt.Sprintf("replay-%d", c.ID))
	_ = os.RemoveAll(dir)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, 0, "", "", err
	}
	// The copies hold the whole database: never left behind.
	defer os.RemoveAll(dir)
	refs := make([]team.GateRef, len(gates))
	for i, g := range gates {
		refs[i] = team.GateRef{Task: g.Task, Step: g.Step}
	}
	cur, err := s.viewHere(ctx, filepath.Join(dir, "this.db"), refs)
	if err != nil {
		return nil, 0, "", "", err
	}
	next, perr := s.viewNext(ctx, c, dir, refs)
	if perr != "" {
		return nil, 0, "", "下一代回放不了：" + perr, nil
	}
	rs, idx := team.CompareGates(gates, cur, next)
	if len(idx) == 0 {
		return rs, 0, "", "", nil
	}
	if _, _, ok, err := team.EvoBudget(ctx, s.DB, limit, s.now()); err != nil {
		return nil, 0, "", "", err
	} else if !ok {
		return rs, 0, "", "这周进化的额度用满了（上限是本月额度的 10%），评判要用额度，下周一再评。", nil
	}
	e, busy := judge(ctx, c.ID, func(t team.Team, m team.Member) string {
		return team.ReplayPrompt(t, m, c.From, c.Version, rs, idx, cur, next)
	})
	if busy {
		return nil, 0, "", "", ErrBusy
	}
	if !e.OK {
		return rs, e.Credits, "", "没评判完：" + e.Error, nil
	}
	team.ApplyVerdicts(rs, idx, e.Reply)
	return rs, e.Credits, "", "", nil
}

// snapshot copies the database to path.
func (s *Service) snapshot(ctx context.Context, path string) error {
	_ = os.Remove(path)
	_, err := s.DB.ExecContext(ctx, "VACUUM INTO ?", path)
	return err
}

// viewHere is this generation's view, read from a copy of the database.
func (s *Service) viewHere(ctx context.Context, path string, refs []team.GateRef) ([]team.GateView, error) {
	if err := s.snapshot(ctx, path); err != nil {
		return nil, err
	}
	db, err := store.Open(path)
	if err != nil {
		return nil, err
	}
	defer db.Close()
	if s.View != nil {
		return s.View(ctx, db, refs), nil
	}
	return team.ViewGates(ctx, db, refs), nil
}

// viewNext is the next generation's: its program, `agentrelay replay`, on
// another copy (it may migrate it). A problem it had is said in words.
func (s *Service) viewNext(ctx context.Context, c Candidate, dir string, refs []team.GateRef) ([]team.GateView, string) {
	bin := filepath.Join(c.App, "Contents", "MacOS", "agentrelay")
	if fi, err := os.Stat(bin); err != nil || !fi.Mode().IsRegular() {
		return nil, "打好的 App 不见了"
	}
	db := filepath.Join(dir, "next.db")
	if err := s.snapshot(ctx, db); err != nil {
		return nil, "没能复制数据库（" + err.Error() + "）"
	}
	in, out := filepath.Join(dir, "in.json"), filepath.Join(dir, "out.json")
	js, _ := json.Marshal(team.ReplayIn{V: team.ReplayV, Gates: refs})
	if err := os.WriteFile(in, js, 0o600); err != nil {
		return nil, err.Error()
	}
	if s.RunNext != nil {
		if err := s.RunNext(ctx, bin, db, in, out); err != nil {
			return nil, err.Error()
		}
	} else {
		rctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(rctx, bin, "replay", "--db", db, "--in", in, "--out", out)
		// Its data directory is the scratch folder, never this one.
		cmd.Env = []string{"PATH=" + s.path(), "HOME=" + os.Getenv("HOME"), "TMPDIR=" + dir, "AGENTRELAY_DATA_DIR=" + dir, "LANG=zh_CN.UTF-8"}
		cmd.Dir = dir
		b, err := cmd.CombinedOutput()
		if err != nil {
			msg := strings.TrimSpace(string(b))
			if strings.Contains(msg, "用法") || strings.Contains(msg, "usage") {
				return nil, "下一代的程序还不会回放"
			}
			return nil, "下一代的程序出错了（" + cut(msg, 200) + "）"
		}
	}
	b, err := os.ReadFile(out)
	if err != nil {
		return nil, "下一代没写回结果"
	}
	var o team.ReplayOut
	if err := json.Unmarshal(b, &o); err != nil || o.V != team.ReplayV {
		return nil, fmt.Sprintf("下一代写回的结果读不懂（版本 %d）", o.V)
	}
	return o.Gates, ""
}

func cut(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

func (s *Service) tellCandidates(ctx context.Context) {
	cs, err := s.candidates(ctx, "sent=0 AND state IN ('passed','regressed','failed')")
	if err != nil {
		s.logf("candidates to tell: %v", err)
		return
	}
	for _, c := range cs {
		if _, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET sent=1 WHERE id=?", c.ID); err != nil {
			s.logf("candidate %d: %v", c.ID, err)
			continue
		}
		if s.NotifyCandidate != nil {
			s.NotifyCandidate(ctx, c)
		}
	}
}

// MarkFix records that the owner handed next generation id's regressions
// to the evolution team (task).
func (s *Service) MarkFix(ctx context.Context, id, task int64) error {
	_, err := s.DB.ExecContext(ctx, "UPDATE evo_candidate SET decided='fix',fix_task=? WHERE id=?", task, id)
	return err
}

// FixText is what to hand to the evolution team for c's regressions:
// the title and where it comes from.
func FixText(c Candidate) (string, string) {
	var where []string
	for _, g := range c.Gates {
		if g.Verdict == "down" {
			where = append(where, g.Code+" "+g.Name()+"："+g.Why)
		}
	}
	title := "修回放评测的退步：" + strings.Join(where, "；")
	return title, fmt.Sprintf("回放评测 · 下一代 %s（进步 %d、持平 %d、退步 %d）", c.Version, c.Up, c.Same, c.Down)
}

// CandidateText is next generation c's phone card: the title, the body and
// its kind (0: ask to upgrade, 1: a regression, 2: it failed).
func CandidateText(c Candidate) (string, string, int) {
	head := "AgentRelay · " + c.From + " → " + c.Version
	var did []string
	for _, it := range c.Items {
		did = append(did, it.Title)
	}
	changed := ""
	if len(did) > 0 {
		changed = fmt.Sprintf("\n改了 %d 件：%s", len(did), strings.Join(did, "；"))
	}
	score := fmt.Sprintf("回放 %d 个关口：进步 %d，持平 %d，退步 %d", c.Up+c.Same+c.Down, c.Up, c.Same, c.Down)
	if c.Skipped > 0 {
		score += fmt.Sprintf("（跳过 %d 个）", c.Skipped)
	}
	switch c.State {
	case "failed":
		return "下一代没评成", head + "\n" + c.Problem + "\n这一代照常用。", 2
	case "regressed":
		var where []string
		for _, g := range c.Gates {
			if g.Verdict == "down" {
				where = append(where, "退步在 "+g.Code+" 的"+g.Name()+"："+g.Why)
			}
		}
		return "下一代先不升：评测有退步", head + "\n" + score + "\n" + strings.Join(where, "\n") + "\n这一代照常用。交给研发修好后会再评测一次。", 1
	}
	body := head + changed + "\n测试：都过了"
	if len(c.Gates) == 0 {
		body += "\n回放：还没有考题，这次没有回放"
	} else {
		body += "\n" + score + "，没有退步"
	}
	if c.Credits > 0 {
		body += fmt.Sprintf("\n评测用了 %.1f 额度", c.Credits)
	}
	return "下一代可以升级了", body + "\n升级装的就是评测过的这一份，等手上的活做完才换。上一代留着。", 0
}

// buildScript builds main (the commit) in a copy: the tests, then the
// App, not installed, kept in the candidate's folder.
func buildScript(repo, data, commit string, id int64) string {
	wt := filepath.Join(data, "evolve", fmt.Sprintf("build-c%d", id))
	out := filepath.Join(data, "evolve", fmt.Sprintf("candidate-%d", id))
	fail := fmt.Sprintf(`fail() { mkdir -p %s; printf '%%s\n' "$1" > %s; echo "failed: $1"; exit 1; }
`, q(filepath.Join(data, "evolve")), q(filepath.Join(data, "evolve", fmt.Sprintf("candidate-%d.failed", id))))
	return "set -uo pipefail\n" + fail + fmt.Sprintf(`repo=%s
wt=%s
out=%s
cd "$repo" || fail "找不到 AgentRelay 的源码"
git -c core.hooksPath=/dev/null fetch --quiet --no-tags origin main || git -c core.hooksPath=/dev/null fetch --quiet --no-tags origin main || fail "拉不到最新的 main（网络或权限）"
rm -rf "$wt"; git worktree prune
git worktree add --quiet --detach "$wt" %s || fail "没能导出 main 的副本"
cleanup() { cd "$repo" && git worktree remove --force "$wt" >/dev/null 2>&1; }
trap cleanup EXIT
cd "$wt"
`, q(repo), q(wt), q(out), q(commit)) + testPart(filepath.Join(data, "evolve", fmt.Sprintf("candidate-%d.test.log", id)), "没有打下一代") + fmt.Sprintf(`scripts/build-app.sh || fail "打包没成功"
rm -rf "$out"; mkdir -p "$out"
ditto dist/AgentRelay.app "$out/AgentRelay.app" || fail "没能存下打好的 App"
touch %s
echo "built $(date +%%H:%%M:%%S)"
`, q(filepath.Join(data, "evolve", fmt.Sprintf("candidate-%d.built", id))))
}

// testPart runs gofmt, go vet and the tests in the current folder (a
// failing package once more); what says what did not happen.
func testPart(log, what string) string {
	return fmt.Sprintf(`test -z "$(gofmt -l ./internal ./cmd)" || fail "main 上有没格式化的 Go 文件，%[2]s"
go vet ./... || fail "go vet 没过，%[2]s"
if ! go test ./... -count=1 2>&1 | tee %[1]s; then
	again=$(grep -E '^FAIL[[:space:]]+agentrelay' %[1]s | awk '{print $2}' | sort -u)
	[ -n "$again" ] || fail "测试没过，%[2]s"
	echo "rerun: $again"
	go test $again -count=1 || fail "测试没过（重跑一次还是没过：$(echo $again | tr '\n' ' ')），%[2]s"
fi
`, q(log), what)
}

// Fix hands next generation id's regressions to the evolution team (交给
// 研发修); limit is the month's credits, envOf the team's environment.
func (s *Service) Fix(ctx context.Context, id int64, limit float64, envOf func(context.Context, int64) (team.Env, error)) (string, error) {
	c, err := s.CandidateOf(ctx, id)
	if err != nil {
		return "", err
	}
	switch {
	case c == nil:
		return "找不到这一代了。", nil
	case c.Decided == "fix":
		return "已经交给研发修了（" + c.FixCode + "）。", nil
	case c.State != "regressed":
		return "这一代的评测没有退步，不用修。", nil
	}
	title, source := FixText(*c)
	out, task, err := team.HandEvoFix(ctx, s.DB, fmt.Sprintf("evo-fix-%d", id), title, source, limit, envOf, s.now())
	if err != nil || task == 0 {
		return out, err
	}
	return out, s.MarkFix(ctx, id, task)
}
