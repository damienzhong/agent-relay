package team

import (
	"bytes"
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"
	"unicode/utf8"

	"agentrelay/internal/redact"
)

// Releases (P3): authorising, running, verifying and rolling back a
// release of a need's accepted version. AgentRelay only orchestrates,
// checks and records; the team's release program (an executable the
// owner configures) does the merge, the deploy, the verification and the
// rollback. It is called as `<program> <action>` (never through a shell)
// with a JSON request on stdin and a JSON answer on stdout; its answers
// are data only, never part of a command or a path.
//
// A plan (R-<task>-<n>) comes from the latest 建议上线 assessment and a
// commit the owner picked whose changes are exactly the assessed
// version's. The program's plan report (the main branch's HEAD, the
// version live, the build to deploy) is recorded and digested. Only the
// project's owner approves it, once; the approval and every step after it
// check the facts again, and a change voids the plan. Steps go merge →
// deploy → verify, one release per project and environment at a time; a
// write action is recorded before it is called and never called twice:
// when its outcome is unknown, only status (with the same request code)
// is asked. A rollback is a plan of its own, approved on its own. No model
// is called anywhere here.

// Release actions.
var releaseActions = map[string]bool{"plan": true, "merge": true, "deploy": true, "status": true, "verify": true, "rollback": true}

// Release limits.
const (
	// PlanValid is how long a plan may be approved.
	PlanValid = 20 * time.Minute
	// MaxReleaseOut bounds the program's answer.
	MaxReleaseOut = 256 << 10
	maxReleaseLog = 8 << 10
	maxEnvs       = 8
)

// ReleaseEnv is one environment of a team's release program.
type ReleaseEnv struct {
	Name       string `json:"name"`
	Production bool   `json:"production"`
}

// ReleaseConfig is a team's release program as saved.
type ReleaseConfig struct {
	Program string       `json:"program"`
	SHA     string       `json:"sha256"`
	Size    int64        `json:"size"`
	Mode    uint32       `json:"mode"`
	Envs    []ReleaseEnv `json:"envs"`
	At      int64        `json:"at"`
	// Problem: why the program cannot be called now ("" when it can).
	Problem string `json:"problem,omitempty"`
}

var envNameRE = regexp.MustCompile(`^[\p{L}\p{N}][\p{L}\p{N} ._-]{0,31}$`)

// inspectProgram checks path is an absolute path to a regular, executable
// file that is not a link, and returns its SHA-256, size and mode.
func inspectProgram(path string) (sum string, size int64, mode uint32, problem string) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return "", 0, 0, "要写绝对路径（以 / 开头，不带 .. 或多余的 /）"
	}
	fi, err := os.Lstat(path)
	switch {
	case errors.Is(err, os.ErrNotExist):
		return "", 0, 0, "文件不存在"
	case err != nil:
		return "", 0, 0, "读不到这个文件"
	case fi.Mode()&os.ModeSymlink != 0:
		return "", 0, 0, "是一个链接，不是普通文件"
	case !fi.Mode().IsRegular():
		return "", 0, 0, "不是普通文件"
	case fi.Mode().Perm()&0o111 == 0:
		return "", 0, 0, "没有执行权限"
	case fi.Mode().Perm()&0o022 != 0:
		return "", 0, 0, "别的用户也能改这个文件（权限过宽）"
	}
	// The folders on the way must not be links either.
	if real, err := filepath.EvalSymlinks(path); err != nil || real != path {
		return "", 0, 0, "路径里有链接，请写它的真实路径"
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return "", 0, 0, "读不到这个文件"
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, 512<<20))
	if err != nil {
		return "", 0, 0, "读不到这个文件"
	}
	return hex.EncodeToString(h.Sum(nil)), n, uint32(fi.Mode().Perm()), ""
}

// SetReleaseConfig saves a team's release program and environments after
// checking the program; anything wrong is refused and said.
func SetReleaseConfig(ctx context.Context, db *sql.DB, env Env, teamID int64, program string, envs []ReleaseEnv) (*ReleaseConfig, error) {
	program = strings.TrimSpace(program)
	sum, size, mode, problem := inspectProgram(program)
	if problem != "" {
		return nil, Invalid("发布执行程序" + problem + "，没有保存。")
	}
	if len(envs) == 0 || len(envs) > maxEnvs {
		return nil, Invalid(fmt.Sprintf("请填 1–%d 个环境。", maxEnvs))
	}
	seen := map[string]bool{}
	for i := range envs {
		envs[i].Name = strings.TrimSpace(envs[i].Name)
		if !envNameRE.MatchString(envs[i].Name) {
			return nil, Invalid("环境名称只能用文字、数字、空格、点、下划线和横线，最多 32 个字。")
		}
		if seen[envs[i].Name] {
			return nil, Invalid("环境「" + envs[i].Name + "」重复了。")
		}
		seen[envs[i].Name] = true
	}
	b, _ := json.Marshal(envs)
	if _, err := db.ExecContext(ctx, `INSERT INTO team_release_config(team_id,program,sha256,size,mode,envs,updated_at) VALUES(?,?,?,?,?,?,?)
 ON CONFLICT(team_id) DO UPDATE SET program=excluded.program,sha256=excluded.sha256,size=excluded.size,mode=excluded.mode,envs=excluded.envs,updated_at=excluded.updated_at`,
		teamID, program, sum, size, mode, string(b), env.now()); err != nil {
		return nil, err
	}
	return ReleaseConfigOf(ctx, db, teamID)
}

// ReleaseConfigOf is a team's release program (nil when none), with what
// stops it from being called now.
func ReleaseConfigOf(ctx context.Context, q querier, teamID int64) (*ReleaseConfig, error) {
	var c ReleaseConfig
	var envs string
	err := q.QueryRowContext(ctx, "SELECT program,sha256,size,mode,envs,updated_at FROM team_release_config WHERE team_id=?", teamID).
		Scan(&c.Program, &c.SHA, &c.Size, &c.Mode, &envs, &c.At)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(envs), &c.Envs)
	c.Problem = programProblem(&c)
	return &c, nil
}

// programProblem checks the program against what was saved: still the
// same regular, executable, unlinked file with the same SHA-256.
func programProblem(c *ReleaseConfig) string {
	sum, _, _, problem := inspectProgram(c.Program)
	switch {
	case problem != "":
		return "发布执行程序" + problem + "，没有调用它。请在团队设置里重新核对。"
	case sum != c.SHA:
		return "发布执行程序在配置后被替换了（SHA-256 从 " + short(c.SHA) + " 变成 " + short(sum) + "），没有调用它。请在团队设置里重新核对。"
	}
	return ""
}

// releaseCalls counts the program's calls in this process (tests).
var releaseCalls atomic.Int64

// Build is a build package or a version as the program reports it.
type Build struct {
	ID      string `json:"id"`
	Version string `json:"version,omitempty"`
	Digest  string `json:"digest,omitempty"`
	Commit  string `json:"commit,omitempty"`
}

func (b *Build) same(o *Build) bool {
	if b == nil || o == nil {
		return b == nil && o == nil
	}
	return b.ID == o.ID && b.Version == o.Version && b.Digest == o.Digest && b.Commit == o.Commit
}

func (b *Build) String() string {
	if b == nil {
		return "（没有）"
	}
	s := b.Version
	if s == "" {
		s = b.ID
	}
	if b.Commit != "" {
		s += " · " + short(b.Commit)
	}
	return s
}

// VerifyCheck is one check of a verification.
type VerifyCheck struct {
	Name   string `json:"name"`
	Actual string `json:"actual"`
	Pass   bool   `json:"pass"`
}

// ReleaseItem is one thing a release may package or deploy (打鸿蒙包、部署
// 服务端…), as the program offers it in its plan answer. The owner ticks
// which ones this release does; only those go to the deploy action.
type ReleaseItem struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Kind string `json:"kind"` // package or deploy
	// Default: ticked when the plan is made.
	Default bool `json:"default,omitempty"`
}

var (
	itemIDRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,39}$`)
	tagRE    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/+-]{0,63}$`)
)

const maxReleaseItems = 12

// offeredItems are the plan answer's items that can be shown and ticked
// (an unnamed, repeated or malformed one is left out).
func offeredItems(in []ReleaseItem) []ReleaseItem {
	var out []ReleaseItem
	seen := map[string]bool{}
	for _, it := range in {
		it.Name = clipRunes(oneLine(it.Name), 30)
		if !itemIDRE.MatchString(it.ID) || seen[it.ID] || it.Name == "" || (it.Kind != "package" && it.Kind != "deploy") || len(out) >= maxReleaseItems {
			continue
		}
		seen[it.ID] = true
		out = append(out, it)
	}
	return out
}

// releaseReq is a request to the program.
type releaseReq struct {
	Request string            `json:"request"`
	Action  string            `json:"action"`
	For     string            `json:"for,omitempty"` // plan: release or rollback
	Env     string            `json:"env"`
	Project string            `json:"project"`
	Commit  string            `json:"commit,omitempty"`
	Build   *Build            `json:"build,omitempty"`
	Expect  map[string]string `json:"expect"`
	// Of: the request whose state status asks for.
	Of string `json:"of,omitempty"`
	// Tag (merge): the tag to put on the merged commit; Items (deploy):
	// the ticked items' IDs.
	Tag   string   `json:"tag,omitempty"`
	Items []string `json:"items,omitempty"`
}

// releaseAns is the program's answer, as data.
type releaseAns struct {
	OK         bool          `json:"ok"`
	State      string        `json:"state"` // done, accepted, failed, not_run, unknown
	MainHead   string        `json:"main_head"`
	Live       *Build        `json:"live"`
	Build      *Build        `json:"build"`
	Previous   *Build        `json:"previous"`
	Compatible *bool         `json:"compatible"`
	Impact     string        `json:"impact"`
	Verify     string        `json:"verify"`
	Recover    string        `json:"recover"`
	Checks     []VerifyCheck `json:"checks"`
	Window     string        `json:"window"`
	Message    string        `json:"message"`
	Effective  *bool         `json:"effective"`
	// Tag: plan, the tag it proposes; merge, the tag it made. Items: plan,
	// what this release may package or deploy.
	Tag   string        `json:"tag,omitempty"`
	Items []ReleaseItem `json:"items,omitempty"`
}

// errUnclear: the call ran (or may have) and its outcome is unknown.
var errUnclear = errors.New("release: outcome unknown")

// callProgram calls the program for one action: the file is checked
// again first (no call when it changed); the call runs without a shell,
// with a clean environment, a timeout and an output limit. stderr only
// goes to the log, redacted.
func callProgram(ctx context.Context, env Env, c *ReleaseConfig, req releaseReq) (*releaseAns, string, error) {
	if !releaseActions[req.Action] {
		return nil, "", Invalid("发布执行程序没有「" + clip(req.Action, 20) + "」这个动作，没有调用。")
	}
	if p := programProblem(c); p != "" {
		return nil, "", Invalid(p)
	}
	in, _ := json.Marshal(req)
	timeout := env.ReleaseTimeout
	if timeout <= 0 {
		timeout = 2 * time.Minute
		if req.Action == "verify" {
			timeout = 15 * time.Minute
		}
	}
	cctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(cctx, c.Program, req.Action)
	cmd.Dir = filepath.Dir(c.Program)
	cmd.Env = []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "LANG=en_US.UTF-8", "HOME=" + os.Getenv("HOME"), "TMPDIR=" + os.TempDir()}
	cmd.Stdin = bytes.NewReader(in)
	var out limited
	out.max = MaxReleaseOut
	var errb limited
	errb.max = maxReleaseLog
	cmd.Stdout, cmd.Stderr = &out, &errb
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	releaseCalls.Add(1)
	err := cmd.Run()
	log := redactLog(errb.String())
	// A write action that ended badly may have done part of its work:
	// its outcome is unknown, never a failure (only status tells).
	write := req.Action == "merge" || req.Action == "deploy" || req.Action == "rollback"
	bad := func(why string) error {
		if write {
			return fmt.Errorf("%w: %s，可能已经执行了一部分", errUnclear, why)
		}
		return Invalid(why + "，按失败处理。")
	}
	switch {
	case cctx.Err() != nil && ctx.Err() == nil:
		return nil, log, fmt.Errorf("%w: 超过 %s 没有回复，已结束进程", errUnclear, durationWords(timeout))
	case ctx.Err() != nil:
		return nil, log, fmt.Errorf("%w: AgentRelay 退出时这次调用还没结束", errUnclear)
	case out.over:
		return nil, log, bad(fmt.Sprintf("发布执行程序的回复超过 %d KB", MaxReleaseOut>>10))
	case err != nil:
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			return nil, log, bad(fmt.Sprintf("发布执行程序退出码 %d", ee.ExitCode()))
		}
		return nil, log, fmt.Errorf("%w: 发布执行程序没能运行", errUnclear)
	}
	var a releaseAns
	if err := json.Unmarshal(out.Bytes(), &a); err != nil {
		return nil, log, bad("发布执行程序的回复不是约定的 JSON")
	}
	a.Message = clipRunes(oneLine(a.Message), 300)
	return &a, log, nil
}

// limited keeps at most max bytes and says when there were more. It has
// no ReadFrom (a bytes.Buffer's would bypass the limit in io.Copy) and
// takes everything it is given, so the program never blocks on a full
// pipe.
type limited struct {
	buf  bytes.Buffer
	max  int
	over bool
}

func (l *limited) Write(p []byte) (int, error) {
	n := len(p)
	if l.buf.Len()+len(p) > l.max {
		l.over = true
		p = p[:max(0, l.max-l.buf.Len())]
	}
	l.buf.Write(p)
	return n, nil
}

func (l *limited) Bytes() []byte  { return l.buf.Bytes() }
func (l *limited) String() string { return l.buf.String() }

// homePathRE finds a local path wherever it stands in a line: any
// absolute path (/Library/…, /etc/…, /usr/local/…, /Applications/…, not
// only a few roots), ~/… and file:///… . It starts after the start of a
// line, a space, a quote, a bracket, = : , ; | > or a full-width mark
// (（ ：“ 等), so "and/or", "5/6" and "https://host/x" are not paths.
//
// A path may contain spaces ("/Users/Ming Zhong/secret dir/a"), and there
// is no way to tell where such a path ends, so everything on the line up to
// the last "/" is part of it, and after that the rest up to the next
// space. The cost is that ordinary words between two slashes on one line
// are hidden with it. For a log shown to the owner, hiding too much is the
// safe side.
var homePathRE = regexp.MustCompile(`(?m)(^|[\s"'(\[<>=:,;|{（［【《〈「『“‘：，；、。！？）】》」』”’])` + pathBody)

// pathBody is the path itself, shared by homePathRE and the $HOME rule.
const pathBody = `((?:file://)?~?/[^\s/"'<>](?:[^/\n"'<>]*/)*[^\s"'<>]*)`

// redactPaths replaces local paths in s with [本机路径].
//
// The paths are found first, while "/Users/me/.ssh/id_rsa" is still whole.
// Replacing $HOME first would leave "[本机路径]/.ssh/id_rsa", whose tail has
// "]" in front and is no longer seen as a path. $HOME is then replaced
// together with whatever follows it, for the case where nothing in front of
// it is a path leader ("x$HOME/.ssh/id_rsa").
func redactPaths(s string) string {
	s = homePathRE.ReplaceAllString(s, "${1}[本机路径]")
	if home := os.Getenv("HOME"); len(home) > 1 {
		re := regexp.MustCompile(regexp.QuoteMeta(strings.TrimRight(home, "/")) +
			`(?:/[^\s/"'<>](?:[^/\n"'<>]*/)*[^\s"'<>]*)?`)
		s = re.ReplaceAllString(s, "[本机路径]")
	}
	return s
}

// redactLog is stderr as shown to the owner: no credentials, no paths on
// this Mac, valid text, bounded.
func redactLog(s string) string {
	s = strings.ToValidUTF8(s, "")
	s = redact.Screen(s)
	s = redactPaths(s)
	return clipRunes(s, 2000)
}

func durationWords(d time.Duration) string {
	if d >= time.Minute {
		return fmt.Sprintf("%d 分钟", int(d.Minutes()))
	}
	return fmt.Sprintf("%d 秒", int(d.Seconds()))
}

// ReleasePlan is a plan's facts: what is released where, as the program
// reported them, and what the owner authorises.
type ReleasePlan struct {
	Project    string   `json:"project"`
	Env        string   `json:"env"`
	Production bool     `json:"production"`
	Impact     string   `json:"impact"`
	Commit     string   `json:"commit"`
	Target     string   `json:"target"` // the assessed version's digest
	MainHead   string   `json:"main_head"`
	Base       string   `json:"base,omitempty"` // the commit the assessed copy came from
	Live       *Build   `json:"live"`
	Build      *Build   `json:"build"`
	Previous   *Build   `json:"previous,omitempty"` // rollback: the build to go back to
	Compatible bool     `json:"compatible,omitempty"`
	Actions    []string `json:"actions"`
	Verify     string   `json:"verify"`
	Recover    string   `json:"recover"`
	// Tag: the tag the merge puts on (合进 main、打 tag). Offered: what the
	// program can package or deploy; Items: the IDs the owner ticked.
	// With items offered and none ticked, the release only merges and
	// tags (no deploy, no verification). A program that offers none
	// deploys its build as before.
	Tag     string        `json:"tag,omitempty"`
	Offered []ReleaseItem `json:"offered,omitempty"`
	Items   []string      `json:"items,omitempty"`
	// Auto: made by AgentRelay because 发布前要我看 is off; it only merges
	// and tags, whatever the program offers.
	Auto bool `json:"auto,omitempty"`
	// Merged: the commit is already on main (an earlier release of this
	// need only merged and tagged); this one only packages and deploys.
	Merged bool `json:"merged,omitempty"`
}

// mergeOnly: an automatic plan, or items were offered and none ticked.
func (p ReleasePlan) mergeOnly() bool {
	return !p.Merged && (p.Auto || len(p.Offered) > 0 && len(p.Items) == 0)
}

// releaseActionsOf are a release plan's steps.
func releaseActionsOf(p ReleasePlan) []string {
	if p.Merged {
		return []string{"deploy", "verify"}
	}
	if p.mergeOnly() {
		return []string{"merge"}
	}
	return []string{"merge", "deploy", "verify"}
}

// planDigest is the SHA-256 the owner approves: the plan's facts and the
// program's SHA-256.
func planDigest(p ReleasePlan, programSHA string) string {
	b, _ := json.Marshal(p)
	h := sha256.Sum256(append(b, []byte("\x00"+programSHA)...))
	return hex.EncodeToString(h[:])
}

// NotAuthorised is what no plan authorises (本次没有授权什么).
var NotAuthorised = []string{"不删除或改写账目等已有数据", "不修改已有成员的权限", "不自动回滚：回滚是另一份计划，要你单独确认", "不允许 AI 追加其他操作", "不授权以后的发布：这份授权只用一次"}

// ReleaseStep is one recorded call of a release.
type ReleaseStep struct {
	ID      int64  `json:"id"`
	Action  string `json:"action"`
	Attempt int    `json:"attempt"`
	Request string `json:"request"`
	State   string `json:"state"`
	// Receipt is the program's answer as data (shown escaped, never run).
	Receipt *releaseAns `json:"receipt,omitempty"`
	Log     string      `json:"log,omitempty"`
	Started int64       `json:"started"`
	Ended   int64       `json:"ended,omitempty"`
}

// Release is one plan and what became of it.
type Release struct {
	ID         int64       `json:"id"`
	Task       int64       `json:"task"`
	Code       string      `json:"code"`
	Kind       string      `json:"kind"`
	Parent     int64       `json:"parent,omitempty"`
	ParentCode string      `json:"parent_code,omitempty"`
	Env        string      `json:"env"`
	Production bool        `json:"production"`
	Plan       ReleasePlan `json:"plan"`
	Digest     string      `json:"digest"`
	ProgramSHA string      `json:"program_sha"`
	Expires    int64       `json:"expires"`
	State      string      `json:"state"`
	Label      string      `json:"label"`
	Reason     string      `json:"reason"`
	Diff       []string    `json:"diff"`
	// VoidKind: why a void plan is void, expired (it may be planned
	// again) or changed (the team checks again first); MovedTo: the main
	// branch's HEAD when it moved away from the plan's.
	VoidKind   string        `json:"void_kind,omitempty"`
	MovedTo    string        `json:"moved_to,omitempty"`
	PauseAfter bool          `json:"pause_after"`
	Held       bool          `json:"held"`
	Channel    string        `json:"approved_channel,omitempty"`
	ApprovedAt int64         `json:"approved_at,omitempty"`
	Manual     string        `json:"manual_note,omitempty"`
	Created    int64         `json:"created"`
	Steps      []ReleaseStep `json:"steps"`
	// Done: the changes in effect now, in words (已合并、未部署…).
	Done []string `json:"done"`
	// Tiers: 平台已接收, 版本已生效, 验证已通过.
	Tiers  [3]bool       `json:"tiers"`
	Checks []VerifyCheck `json:"checks"`
	Window string        `json:"window,omitempty"`
	// Rollback: the rollback plan of this release (nil when none).
	Rollback *Release `json:"rollback,omitempty"`
}

// ReleaseLabels name the states.
var ReleaseLabels = map[string]string{"plan": "待你授权", "void": "计划已失效", "cancelled": "暂不发布", "blocked": "转人工接管", "approved": "发布中",
	"running": "发布中", "paused": "已暂停", "unclear": "待核对", "reconfirm": "待你重新确认", "manual": "人工接管", "failed": "发布失败",
	"verify_failed": "验证失败", "live": "已上线", "rolled_back": "已回滚"}

// held states: the plan occupies its project and environment.
var releaseOpen = map[string]bool{"approved": true, "running": true, "paused": true, "unclear": true, "reconfirm": true, "verify_failed": true}

const releaseSelect = `SELECT r.id,r.task_id,r.code,r.kind,COALESCE(r.parent,0),COALESCE(p.code,''),r.env,r.production,r.plan,r.digest,r.program_sha,r.expires_at,r.state,r.reason,r.diff,r.void_kind,r.moved_to,
 r.pause_after,r.held,r.approved_channel,r.approved_at,r.manual_note,r.created_at FROM team_release r LEFT JOIN team_release p ON p.id=r.parent`

func scanRelease(row interface{ Scan(...any) error }) (*Release, error) {
	var r Release
	var plan, diff string
	if err := row.Scan(&r.ID, &r.Task, &r.Code, &r.Kind, &r.Parent, &r.ParentCode, &r.Env, &r.Production, &plan, &r.Digest, &r.ProgramSHA, &r.Expires, &r.State,
		&r.Reason, &diff, &r.VoidKind, &r.MovedTo, &r.PauseAfter, &r.Held, &r.Channel, &r.ApprovedAt, &r.Manual, &r.Created); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(plan), &r.Plan)
	_ = json.Unmarshal([]byte(diff), &r.Diff)
	if r.Diff == nil {
		r.Diff = []string{}
	}
	r.Label = ReleaseLabels[r.State]
	return &r, nil
}

// releaseByID reads a release with its steps.
func releaseByID(ctx context.Context, q querier, id int64) (*Release, error) {
	r, err := scanRelease(q.QueryRowContext(ctx, releaseSelect+" WHERE r.id=?", id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, Invalid("找不到这份发布计划，请刷新。")
	}
	if err != nil {
		return nil, err
	}
	rows, err := q.QueryContext(ctx, "SELECT id,action,attempt,request,state,receipt,log,started_at,ended_at FROM team_release_step WHERE release_id=? ORDER BY id", id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	r.Steps = []ReleaseStep{}
	for rows.Next() {
		var s ReleaseStep
		var receipt string
		if err := rows.Scan(&s.ID, &s.Action, &s.Attempt, &s.Request, &s.State, &receipt, &s.Log, &s.Started, &s.Ended); err != nil {
			return nil, err
		}
		if receipt != "" && receipt != "{}" {
			var a releaseAns
			if json.Unmarshal([]byte(receipt), &a) == nil {
				s.Receipt = &a
			}
		}
		r.Steps = append(r.Steps, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	r.summarise()
	if r.State == "live" && r.Kind == "release" && r.Plan.mergeOnly() {
		r.Label = "已合进 main"
	}
	return r, nil
}

// summarise fills what is in effect, the tiers and the checks.
func (r *Release) summarise() {
	r.Done, r.Checks = []string{}, []VerifyCheck{}
	last := map[string]*ReleaseStep{}
	for i := range r.Steps {
		last[r.Steps[i].Action] = &r.Steps[i]
	}
	word := map[string][2]string{"merge": {"已合并", "未合并"}, "deploy": {"已部署", "未部署"}, "verify": {"验证已通过", "未验证"}, "rollback": {"已回滚应用", "未回滚"}}
	for _, a := range r.Plan.Actions {
		w, ok := word[a]
		if !ok {
			continue
		}
		s := last[a]
		switch {
		case s != nil && s.State == "done" && (a != "verify" || verifyPassed(s.Receipt)):
			r.Done = append(r.Done, w[0])
		case s != nil && s.State == "done" && a == "verify":
			r.Done = append(r.Done, "验证未通过")
		case s != nil && (s.State == "unclear" || s.State == "sending"):
			r.Done = append(r.Done, strings.TrimPrefix(w[1], "未")+"结果不明")
		case s != nil && s.State == "failed":
			r.Done = append(r.Done, strings.TrimPrefix(w[1], "未")+"失败")
		default:
			r.Done = append(r.Done, w[1])
		}
	}
	deploy := last["deploy"]
	if r.Kind == "rollback" {
		deploy = last["rollback"]
	}
	if deploy != nil && deploy.State == "done" && deploy.Receipt != nil {
		r.Tiers[0] = true
		r.Tiers[1] = deploy.Receipt.State == "done" || deploy.Receipt.Effective != nil && *deploy.Receipt.Effective
	}
	if v := last["verify"]; v != nil && v.State == "done" && v.Receipt != nil {
		r.Checks, r.Window = v.Receipt.Checks, v.Receipt.Window
		if r.Checks == nil {
			r.Checks = []VerifyCheck{}
		}
		if v.Receipt.Live != nil && r.Tiers[0] {
			r.Tiers[1] = true
		}
		r.Tiers[2] = verifyPassed(v.Receipt)
	}
}

// verifyPassed: the verification finished, every check passed, and there
// is at least one (no checks or no result is never a pass).
func verifyPassed(a *releaseAns) bool {
	if a == nil || !a.OK || a.State != "done" || len(a.Checks) == 0 {
		return false
	}
	for _, c := range a.Checks {
		if !c.Pass {
			return false
		}
	}
	return true
}

// ReleasesOf are a need's releases, newest first, each rollback under its
// release.
func ReleasesOf(ctx context.Context, q querier, task int64) ([]Release, error) {
	rows, err := q.QueryContext(ctx, "SELECT id FROM team_release WHERE task_id=? AND kind='release' ORDER BY id DESC", task)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		ids = append(ids, id)
	}
	rows.Close()
	out := []Release{}
	for _, id := range ids {
		r, err := releaseByID(ctx, q, id)
		if err != nil {
			return nil, err
		}
		var rb int64
		if q.QueryRowContext(ctx, "SELECT id FROM team_release WHERE parent=? ORDER BY id DESC LIMIT 1", id).Scan(&rb) == nil {
			if r.Rollback, err = releaseByID(ctx, q, rb); err != nil {
				return nil, err
			}
		}
		out = append(out, *r)
	}
	return out, nil
}

// releaseEvent records an event of a release in the need's record.
func releaseEvent(ctx context.Context, db *sql.DB, env Env, task int64, kind, request, text string) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := env.now()
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=?", now, task); err != nil {
		return err
	}
	if err := event(ctx, tx, task, 0, 0, kind, request, text, now); err != nil {
		return err
	}
	return tx.Commit()
}

// ReleaseReady says why a need cannot get a release plan now ("" when it
// can): its latest assessment must be 建议上线, and the team's release
// program must be configured and unchanged.
func ReleaseReady(ctx context.Context, q querier, w *Work, a *Assessment) string {
	switch {
	case a == nil || a.Verdict != "release":
		return "只有最新一次评估是「建议上线」时才能准备发布。"
	case w.State != "pending":
		return "这个需求现在是「" + w.Label + "」，还不能准备发布。"
	}
	c, err := ReleaseConfigOf(ctx, q, w.TeamID)
	switch {
	case err != nil:
		return "读不到发布执行程序的配置。"
	case c == nil:
		return "还没有配置发布执行程序：请在「团队设置 → 发布」里填写执行程序的绝对路径和环境列表。没有它，AgentRelay 不会出发布计划，也不会显示成功。"
	case c.Problem != "":
		return c.Problem
	}
	return ""
}

// PlanIn is a request for a release plan.
type PlanIn struct {
	Task    int64  `json:"task"`
	Commit  string `json:"commit"`
	Env     string `json:"env"`
	Request string `json:"request"`
	// auto: AutoRelease's plan (merge and tag only).
	auto bool
}

// Planned is what PlanRelease did: the plan, or why there is none (the
// files that differ from the assessed version, when that is why).
type Planned struct {
	Release *Release `json:"release,omitempty"`
	Text    string   `json:"text"`
	Diff    []string `json:"diff,omitempty"`
	// Moved: the main branch is no longer the assessed copy's base; the
	// team checks again (查看新增改动 lists From..To).
	Moved *Moved `json:"moved,omitempty"`
}

// Moved is the main branch moved from the assessed base to a new HEAD.
type Moved struct {
	From string `json:"from"`
	To   string `json:"to"`
}

// assessedBase is the commit the assessed version's copy was exported
// from: the base of the develop round whose product the latest test took.
func assessedBase(ctx context.Context, q querier, task int64) (string, error) {
	var input, flow string
	if err := q.QueryRowContext(ctx, "SELECT need_flow FROM team_task WHERE id=?", task).Scan(&flow); err != nil {
		return "", err
	}
	if flow == NeedSolo {
		// 一个人干: the develop round the owner passed.
		if err := q.QueryRowContext(ctx, `SELECT s.input_version FROM team_step s JOIN team_decision d ON d.step_id=s.id AND d.kind='approve'
 WHERE s.task_id=? AND s.kind=? ORDER BY s.id DESC LIMIT 1`, task, StepDevelop).Scan(&input); err != nil {
			return "", err
		}
		_, base := devBase(&Step{Input: input})
		return base, nil
	}
	if err := q.QueryRowContext(ctx, "SELECT input_version FROM team_step WHERE task_id=? AND kind=? ORDER BY id DESC LIMIT 1", task, StepTest).Scan(&input); err != nil {
		return "", err
	}
	n, _ := testOf(&Step{Input: input})
	var dev string
	if err := q.QueryRowContext(ctx, "SELECT input_version FROM team_step WHERE task_id=? AND kind=? AND round=? ORDER BY id DESC LIMIT 1", task, StepDevelop, n).Scan(&dev); err != nil {
		return "", err
	}
	_, base := devBase(&Step{Input: dev})
	return base, nil
}

// PlanRelease makes a release plan of a need's latest 建议上线 version from
// the commit the owner picked: the commit's changes against the developer
// copy's base must be exactly the assessed version's; then the program's
// plan report is recorded. Nothing is written anywhere but AgentRelay's
// own records; plan is a read-only action of the program.
func PlanRelease(ctx context.Context, db *sql.DB, env Env, teamID int64, in PlanIn) (Planned, error) {
	if !requestRE.MatchString(in.Request) {
		return Planned{}, Invalid("请求无效，请刷新页面后重试。")
	}
	var seen int64
	if db.QueryRowContext(ctx, `SELECT r.id FROM team_release r JOIN team_event e ON e.task_id=r.task_id AND e.kind='release_plan'
 WHERE e.source_event=? AND r.approval IS NULL AND e.text LIKE '生成了发布计划 ' || r.code || '：%'`, in.Request).Scan(&seen) == nil {
		r, err := releaseByID(ctx, db, seen)
		return Planned{Release: r, Text: "这份计划已经生成过了。"}, err
	}
	w, err := GetWork(ctx, db, teamID, in.Task, env.Handoff)
	if err != nil {
		return Planned{}, err
	}
	if w.SourceKind != "need" {
		return Planned{}, Invalid("这个任务不能发布。")
	}
	if p := ReleaseReady(ctx, db, w, w.Assessment); p != "" {
		return Planned{Text: p}, nil
	}
	a := w.Assessment
	c, _ := ReleaseConfigOf(ctx, db, w.TeamID)
	var renv *ReleaseEnv
	for i := range c.Envs {
		if c.Envs[i].Name == in.Env {
			renv = &c.Envs[i]
		}
	}
	if renv == nil {
		return Planned{}, Invalid("请从配置的环境里选一个。")
	}
	if !fullCommitRE.MatchString(in.Commit) {
		return Planned{}, Invalid("请从提交列表里选一个提交。")
	}
	// The commit's changes against the base the assessed copy came from.
	n, err := releaseCount(ctx, db, w.ID)
	if err != nil {
		return Planned{}, err
	}
	code := fmt.Sprintf("R-%d-%d", w.ID, n+1)
	diff, sum, err := commitAgainst(ctx, env, db, w, a, in.Commit, code)
	if err != nil {
		return Planned{}, err
	}
	if sum != a.Target {
		return Planned{Text: fmt.Sprintf("提交 %s 的改动和评估的版本（%s）不一致，没有生成发布计划。下面是不一样的文件。", short(in.Commit), a.TargetName), Diff: diff}, nil
	}
	var project string
	_ = db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", w.TeamID).Scan(&project)
	ans, log, err := callProgram(ctx, env, c, releaseReq{Request: code + "-P", Action: "plan", For: "release", Env: renv.Name, Project: project, Commit: in.Commit, Expect: map[string]string{}})
	if err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return Planned{Text: "发布执行程序没有给出计划：" + string(bad)}, nil
		}
		return Planned{Text: "发布执行程序没有给出计划：" + strings.TrimPrefix(err.Error(), errUnclear.Error()+": ") + "。"}, nil
	}
	if !ans.OK || ans.MainHead == "" || ans.Live == nil || ans.Build == nil {
		return Planned{Text: "发布执行程序的计划报告缺主分支、线上版本或构建包，没有生成发布计划。" + ans.Message}, nil
	}
	// The main branch must still be the commit the assessed copy came
	// from: anything merged since was never tested with this version.
	base, err := assessedBase(ctx, db, w.ID)
	if err != nil || !fullCommitRE.MatchString(base) {
		return Planned{Text: "找不到评估版本副本的基线提交，没法核对主分支，没有生成发布计划。请交给团队重新核验。"}, nil
	}
	merged := false
	if ans.MainHead != base {
		// Merged and tagged before by a release of this need that did
		// nothing else: packaging and deploying it now is allowed.
		var done int
		_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_release WHERE task_id=? AND kind='release' AND state='live' AND commit_sha=?", w.ID, in.Commit).Scan(&done)
		merged = done > 0 && ans.MainHead == in.Commit && !in.auto
	}
	if ans.MainHead != base && !merged {
		return Planned{Text: fmt.Sprintf("主分支已从 %s 变成 %s。评估的版本基于 %s，主分支上新增的改动没有和它一起验收过，没有生成发布计划。请交给团队重新核验。", short(base), short(ans.MainHead), short(base)),
			Moved: &Moved{From: base, To: ans.MainHead}}, nil
	}
	plan := ReleasePlan{Project: ProjectName(ctx, db, project), Env: renv.Name, Production: renv.Production, Impact: clipRunes(oneLine(ans.Impact), 120), Commit: in.Commit,
		Target: a.Target, MainHead: ans.MainHead, Base: base, Live: ans.Live, Build: ans.Build,
		Verify: clipRunes(oneLine(ans.Verify), 200), Recover: clipRunes(oneLine(ans.Recover), 200)}
	if tagRE.MatchString(ans.Tag) {
		plan.Tag = ans.Tag
	}
	plan.Offered = offeredItems(ans.Items)
	for _, it := range plan.Offered {
		if it.Default && !in.auto {
			plan.Items = append(plan.Items, it.ID)
		}
	}
	plan.Auto, plan.Merged = in.auto, merged
	if merged {
		plan.Tag = ""
		if len(plan.Offered) == 0 {
			return Planned{Text: "这一版已经合进 main 了，发布执行程序没有给出可以打包或部署的项，没有生成发布计划。"}, nil
		}
	}
	plan.Actions = releaseActionsOf(plan)
	if plan.Impact == "" {
		plan.Impact = "未说明"
	}
	digest := planDigest(plan, c.SHA)
	b, _ := json.Marshal(plan)
	now := env.now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Planned{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, `INSERT INTO team_release(task_id,team_id,code,kind,env,production,commit_sha,target,check_step,plan,digest,program_sha,expires_at,state,created_at,updated_at)
 VALUES(?,?,?,'release',?,?,?,?,?,?,?,?,?,'plan',?,?)`, w.ID, w.TeamID, code, renv.Name, renv.Production, in.Commit, a.Target, a.Step, string(b), digest, c.SHA, now+PlanValid.Milliseconds(), now, now)
	if err != nil {
		return Planned{}, err
	}
	id, _ := res.LastInsertId()
	ab, _ := json.Marshal(ans)
	if _, err := tx.ExecContext(ctx, "INSERT INTO team_release_step(release_id,action,request,state,receipt,log,started_at,ended_at) VALUES(?,'plan',?,'done',?,?,?,?)",
		id, code+"-P", string(ab), log, now, env.now()); err != nil {
		return Planned{}, err
	}
	text := fmt.Sprintf("生成了发布计划 %s：把 %s 发布到%s。等你授权；授权前不会合并、部署或验证。", code, short(in.Commit), renv.Name)
	if len(plan.Offered) > 0 {
		text = fmt.Sprintf("生成了发布计划 %s：把 %s 合进 main%s，%s。等你授权；授权前不会合并、打包或部署。", code, short(in.Commit), tagWords(plan), itemWords(plan))
	}
	// One timeline line; its request makes the same click twice one plan.
	if err := event(ctx, tx, w.ID, 0, 0, "release_plan", in.Request, text, now); err != nil {
		return Planned{}, err
	}
	if err := tx.Commit(); err != nil {
		return Planned{}, err
	}
	r, err := releaseByID(ctx, db, id)
	return Planned{Release: r, Text: text}, err
}

func releaseCount(ctx context.Context, q querier, task int64) (int, error) {
	var n int
	err := q.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_release WHERE task_id=? AND kind='release'", task).Scan(&n)
	return n, err
}

// commitAgainst exports commit into the release's folder and compares it
// with the base the assessed copy was exported from: the files that
// differ from the assessed copy, and the digest of the commit's changes
// against that base (the assessed version's digest when they agree).
func commitAgainst(ctx context.Context, env Env, q querier, w *Work, a *Assessment, commit, code string) ([]string, string, error) {
	rel, err := assessedCopy(ctx, env, q, w, a)
	if err != nil {
		return nil, "", err
	}
	_, base, _, err := ReadFile(env.Handoff, manifestOf(rel))
	if err != nil {
		return nil, "", Invalid("读不到评估版本副本的导出清单，没法核对提交。")
	}
	dir := filepath.Join("agentrelay", Code(w.ID), strings.ToLower(code))
	// One folder per check: a plan that was not made (the commit did not
	// match) keeps its copy, and the next check exports again beside it.
	var names []string
	for i := 1; i <= 20; i++ {
		names = append(names, filepath.Join(dir, fmt.Sprintf("commit-%d", i)))
	}
	out, err := exportAt(ctx, env, names, commit, dir)
	if err != nil {
		return nil, "", err
	}
	// The commit's copy measured against the assessed copy's base.
	if _, _, err := Publish(env.Handoff, manifestOf(out)+".base", base); err != nil {
		return nil, "", err
	}
	var manifest map[string]string
	_ = json.Unmarshal(base, &manifest)
	_, sum := changesWith(env.Handoff, out, manifest)
	return copyDiff(env.Handoff, rel, out), sum, nil
}

// assessedCopy is the copy of the assessed version (relative to the
// handoff folder): the check step's, or for 一个人干 the developer's copy
// the owner passed.
func assessedCopy(ctx context.Context, env Env, q querier, w *Work, a *Assessment) (string, error) {
	if solo(w) {
		var rel string
		err := q.QueryRowContext(ctx, "SELECT copy FROM team_product WHERE task_id=? AND step_id=? AND digest=?", w.ID, a.Step, a.Target).Scan(&rel)
		if errors.Is(err, sql.ErrNoRows) || err == nil && rel == "" {
			return "", Invalid("找不到评估版本的副本了，没法核对提交。")
		}
		return rel, err
	}
	chain, err := chainOf(ctx, q, w.ID)
	if err != nil {
		return "", err
	}
	var target *loopStep
	for i := range chain {
		if chain[i].ID == a.Step {
			target = &chain[i]
		}
	}
	if target == nil {
		return "", Invalid("找不到评估的那一版。")
	}
	rel, ok := snapshotOf(env.Handoff, stepWork(w, &Step{ID: target.ID, Kind: target.Kind, Round: target.Round, Input: target.Input}))
	if !ok {
		return "", Invalid("找不到评估版本的副本了，没法核对提交。")
	}
	return rel, nil
}

// changesWith is changesOf against a given manifest.
func changesWith(handoff, rel string, manifest map[string]string) ([]string, string) {
	root := filepath.Join(handoff, rel)
	seen := map[string]bool{}
	type change struct{ op, name, sum string }
	var all []change
	_ = walkCopy(root, func(name string) {
		seen[name] = true
		s, _, err := streamSum(root, name, maxSnapshotBytes)
		if err != nil {
			s = "unreadable"
		}
		if old, ok := manifest[name]; !ok {
			all = append(all, change{"新增", name, s})
		} else if s != old {
			all = append(all, change{"修改", name, s})
		}
	})
	for name := range manifest {
		if !seen[name] {
			all = append(all, change{"删除", name, ""})
		}
	}
	sort.Slice(all, func(i, j int) bool {
		return all[i].name < all[j].name || all[i].name == all[j].name && all[i].op < all[j].op
	})
	h := sha256.New()
	var changed []string
	for _, c := range all {
		changed = append(changed, c.op+" "+c.name)
		fmt.Fprintf(h, "%s\x00%s\x00%s\n", c.op, c.name, c.sum)
	}
	return changed, "sha256:" + hex.EncodeToString(h.Sum(nil))
}

// CancelRelease is 暂不发布: the plan is void, nothing is called.
func CancelRelease(ctx context.Context, db *sql.DB, env Env, teamID, id int64, request string) (Decided, error) {
	r, err := releaseOfTeam(ctx, db, teamID, id)
	if err != nil {
		return Decided{}, err
	}
	res, err := db.ExecContext(ctx, "UPDATE team_release SET state='cancelled',reason='你选择了暂不发布。',updated_at=? WHERE id=? AND state IN ('plan','blocked')", env.now(), id)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Decided{Text: r.Code + " 现在是「" + r.Label + "」，这次没有改变。"}, nil
	}
	text := "你选择了暂不发布 " + r.Code + "：计划作废，没有合并、部署或验证。"
	return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_cancel", request, text)
}

func releaseOfTeam(ctx context.Context, q querier, teamID, id int64) (*Release, error) {
	r, err := releaseByID(ctx, q, id)
	if err != nil {
		return nil, err
	}
	var t int64
	_ = q.QueryRowContext(ctx, "SELECT team_id FROM team_release WHERE id=?", id).Scan(&t)
	if teamID != 0 && t != teamID {
		return nil, Invalid("找不到这份发布计划，请刷新。")
	}
	return r, nil
}

// freshFacts asks the program for the plan facts now (read-only) and
// lists what differs from the plan; the second result is the facts.
func freshFacts(ctx context.Context, env Env, db *sql.DB, r *Release, c *ReleaseConfig, purpose string) ([]string, *releaseAns, error) {
	var project string
	_ = db.QueryRowContext(ctx, "SELECT t.project FROM ai_team t JOIN team_release r ON r.team_id=t.id WHERE r.id=?", r.ID).Scan(&project)
	n := 0
	for _, s := range r.Steps {
		if s.Action == "plan" {
			n++
		}
	}
	for_ := "release"
	if r.Kind == "rollback" {
		for_ = "rollback"
	}
	req := releaseReq{Request: fmt.Sprintf("%s-P%d", r.Code, n+1), Action: "plan", For: for_, Env: r.Env, Project: project, Commit: r.Plan.Commit, Expect: map[string]string{}}
	ans, log, err := callProgram(ctx, env, c, req)
	if err != nil {
		return nil, nil, err
	}
	now := env.now()
	ab, _ := json.Marshal(ans)
	// Numbered in the statement: two checks at once each get their own.
	if _, err := db.ExecContext(ctx, `INSERT INTO team_release_step(release_id,action,attempt,request,state,receipt,log,started_at,ended_at)
 SELECT ?,'plan',COALESCE(MAX(attempt),0)+1,?,'done',?,?,?,? FROM team_release_step WHERE release_id=? AND action='plan'`,
		r.ID, req.Request, string(ab), log, now, now, r.ID); err != nil {
		return nil, nil, err
	}
	_ = purpose
	return nil, ans, nil
}

// planDiff lists what differs between the plan and the facts now.
func planDiff(r *Release, ans *releaseAns, mainHead string, live *Build) []string {
	var d []string
	if ans.MainHead != mainHead {
		d = append(d, fmt.Sprintf("主分支从 %s 变成 %s", short(mainHead), short(ans.MainHead)))
	}
	if !ans.Live.same(live) {
		d = append(d, "线上版本从 "+live.String()+" 变成 "+ans.Live.String())
	}
	want := r.Plan.Build
	if r.Kind == "rollback" {
		want = r.Plan.Previous
		if !ans.Previous.same(want) {
			d = append(d, "可回滚的旧包从 "+want.String()+" 变成 "+ans.Previous.String())
		}
	} else if !ans.Build.same(want) {
		d = append(d, "构建包从 "+want.String()+" 变成 "+ans.Build.String())
	}
	return d
}

// Approve is the owner's approval of a plan, from the console or the
// phone. Digest is the plan digest the button was made for. Owner is set
// by the caller only for the project's owner (the console's session, or
// a tap from the owner's verified private chat).
type Approve struct {
	Release int64  `json:"release"`
	Digest  string `json:"digest"`
	Request string `json:"request"`
	Owner   bool   `json:"-"`
	Channel string `json:"-"`
}

// recheck checks a plan before its approval: still within its validity,
// the program the same, the plan's own digest the same, and the main
// branch, the version live and the build as planned (asked again). What
// differs is listed; a void plan is never approved.
//
// The void kind is expired when the plan only ran out of time (it may be
// planned again); changed for anything else (the team checks again).
// moved is the main branch's HEAD now when it moved.
func recheck(ctx context.Context, db *sql.DB, env Env, r *Release) (d []string, kind, moved string, err error) {
	expired := env.now() > r.Expires
	if expired {
		d = append(d, "计划已过期（"+time.UnixMilli(r.Expires).Format("15:04")+" 前有效）")
	}
	c, err := ReleaseConfigOf(ctx, db, teamOfRelease(ctx, db, r.ID))
	if err != nil {
		return nil, "", "", err
	}
	switch {
	case c == nil:
		return append(d, "发布执行程序的配置不见了"), "changed", "", nil
	case c.Problem != "":
		return append(d, c.Problem), "changed", "", nil
	case c.SHA != r.ProgramSHA:
		return append(d, "发布执行程序换了一个（SHA-256 从 "+short(r.ProgramSHA)+" 变成 "+short(c.SHA)+"）"), "changed", "", nil
	}
	if planDigest(r.Plan, r.ProgramSHA) != r.Digest {
		return append(d, "计划内容和生成时的摘要对不上"), "changed", "", nil
	}
	if expired {
		return d, "expired", "", nil
	}
	_, ans, err := freshFacts(ctx, env, db, r, c, "approve")
	if err != nil {
		var bad Invalid
		if errors.As(err, &bad) {
			return []string{string(bad)}, "changed", "", nil
		}
		if errors.Is(err, errUnclear) {
			return []string{"没能向发布执行程序核对计划：" + strings.TrimPrefix(err.Error(), errUnclear.Error()+": ")}, "changed", "", nil
		}
		return nil, "", "", err
	}
	d = planDiff(r, ans, r.Plan.MainHead, r.Plan.Live)
	if ans.MainHead != r.Plan.MainHead {
		moved = ans.MainHead
	}
	return d, "changed", moved, nil
}

func teamOfRelease(ctx context.Context, q querier, id int64) int64 {
	var t int64
	_ = q.QueryRowContext(ctx, "SELECT team_id FROM team_release WHERE id=?", id).Scan(&t)
	return t
}

// void marks a plan void with what differs; its old buttons do nothing
// from then on.
func voidRelease(ctx context.Context, db *sql.DB, env Env, r *Release, diff []string, kind, moved, request string) error {
	b, _ := json.Marshal(diff)
	res, err := db.ExecContext(ctx, "UPDATE team_release SET state='void',reason=?,diff=?,void_kind=?,moved_to=?,held=0,updated_at=? WHERE id=? AND state='plan'",
		strings.Join(diff, "；")+"。", string(b), kind, moved, env.now(), r.ID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	return releaseEvent(ctx, db, env, r.Task, "release_void", request, r.Code+" 已失效："+strings.Join(diff, "；")+"。没有执行任何写动作，"+voidNext(kind)+"。")
}

// voidNext is what follows a void plan, by why it is void.
func voidNext(kind string) string {
	if kind == "expired" {
		return "可以重新生成计划"
	}
	return "请交给团队重新核验"
}

// ApproveRelease records the owner's approval of a plan and starts it (the
// runner then runs its steps). Once per plan: a repeated or second tap,
// an old button (another digest), a void or used plan does nothing and
// says so. Only the owner approves; nothing else (a design approval, a
// passed experience or test, a chat reply) is an authorisation.
func ApproveRelease(ctx context.Context, db *sql.DB, env Env, teamID int64, a Approve) (Decided, error) {
	if !requestRE.MatchString(a.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if channelNames[a.Channel] == "" {
		a.Channel = "console"
	}
	r, err := releaseOfTeam(ctx, db, teamID, a.Release)
	if err != nil {
		return Decided{}, err
	}
	var by int64
	if db.QueryRowContext(ctx, "SELECT id FROM team_release WHERE approval=?", a.Request).Scan(&by) == nil {
		return Decided{Done: by == r.ID, Text: r.Code + " 已经按这次批准开始了，这次没有再执行。"}, nil
	}
	if !a.Owner {
		return Decided{Text: "只有绑定的本人能批准发布，这次没有生效。请在已验证的私聊或这台 Mac 的控制台上操作。"}, nil
	}
	if a.Digest != r.Digest {
		return Decided{Text: "这个按钮对应的计划已经变了，旧按钮不再生效。请看 " + r.Code + " 的最新计划。"}, nil
	}
	if r.Plan.Merged && len(r.Plan.Items) == 0 && r.State == "plan" {
		return Decided{Text: r.Code + " 一项打包或部署都没勾。这一版已经合进 main，没有别的可做；勾上要做的项再批准。"}, nil
	}
	if r.State != "plan" {
		t := r.Code + " 现在是「" + r.Label + "」，这次没有执行。"
		if r.ApprovedAt > 0 {
			t = r.Code + " 的授权已经用过（" + time.UnixMilli(r.ApprovedAt).Format("01-02 15:04") + "），一份授权只用一次，这次没有执行任何动作。"
		}
		return Decided{Text: t}, nil
	}
	diff, kind, moved, err := recheck(ctx, db, env, r)
	if err != nil {
		return Decided{}, err
	}
	if len(diff) > 0 {
		if err := voidRelease(ctx, db, env, r, diff, kind, moved, a.Request); err != nil {
			return Decided{}, err
		}
		return Decided{Text: r.Code + " 已失效：" + strings.Join(diff, "；") + "。没有执行任何写动作，" + voidNext(kind) + "。"}, nil
	}
	now := env.now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	if r.Kind == "rollback" && r.Parent != 0 {
		// The rollback takes over its release's hold on the environment.
		if _, err := tx.ExecContext(ctx, "UPDATE team_release SET held=0 WHERE id=?", r.Parent); err != nil {
			return Decided{}, err
		}
	}
	res, err := tx.ExecContext(ctx, "UPDATE team_release SET state='approved',held=1,approval=?,approved_channel=?,approved_at=?,updated_at=? WHERE id=? AND state='plan' AND digest=?",
		a.Request, a.Channel, now, now, r.ID, a.Digest)
	if err != nil {
		if strings.Contains(err.Error(), "UNIQUE constraint failed: team_release.team_id") {
			tx.Rollback()
			var other string
			_ = db.QueryRowContext(ctx, "SELECT code FROM team_release WHERE team_id=? AND env=? AND held=1", teamOfRelease(ctx, db, r.ID), r.Env).Scan(&other)
			return Decided{Text: fmt.Sprintf("%s 正在占用%s，同一环境同时只能有一次发布。等它结束后再批准 %s。", other, r.Env, r.Code)}, nil
		}
		if strings.Contains(err.Error(), "UNIQUE constraint failed: team_release.approval") {
			tx.Rollback()
			return Decided{Text: r.Code + " 已经按这次批准开始了，这次没有再执行。"}, nil
		}
		return Decided{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		tx.Rollback()
		r2, _ := releaseByID(ctx, db, r.ID)
		return Decided{Text: r.Code + " 现在是「" + r2.Label + "」，这次没有执行。"}, nil
	}
	what := "合并、部署和上线验证"
	if len(r.Plan.Offered) > 0 {
		what = "合进 main" + tagWords(r.Plan) + "，" + itemWords(r.Plan)
	}
	if r.Plan.Merged {
		what = strings.TrimPrefix(itemWords(r.Plan), "还要")
	}
	if r.Kind == "rollback" {
		what = "回滚应用和恢复检查"
	}
	text := fmt.Sprintf("你在%s批准了 %s：只授权%s，只用这一次。回滚要另行确认；这不授权以后的发布。", channelNames[a.Channel], r.Code, what)
	if a.Channel == "auto" {
		text = fmt.Sprintf("发布前要我看关着，AgentRelay 自动批准了 %s：只合进 main%s，不打包、不部署，只用这一次。", r.Code, tagWords(r.Plan))
	}
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=?", now, r.Task); err != nil {
		return Decided{}, err
	}
	if err := event(ctx, tx, r.Task, 0, 0, "release_approved", a.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	return Decided{Done: true, Text: text}, nil
}

// ReleasesToRun are the releases the runner moves on (approved or
// running, not waiting for anyone).
func ReleasesToRun(ctx context.Context, db *sql.DB) ([]int64, error) {
	rows, err := db.QueryContext(ctx, "SELECT id FROM team_release WHERE state IN ('approved','running') ORDER BY id")
	if err != nil {
		return nil, err
	}
	return scanInts(rows)
}

// RecoverReleases runs once at start, before any release moves: a write
// action recorded as sending (the call may have happened) becomes unclear,
// and so does its release; it is never called again by itself.
func RecoverReleases(ctx context.Context, db *sql.DB, env Env) (int, error) {
	rows, err := db.QueryContext(ctx, "SELECT DISTINCT release_id FROM team_release_step WHERE state='sending' AND action<>'plan' AND action<>'status'")
	if err != nil {
		return 0, err
	}
	ids, err := scanInts(rows)
	if err != nil {
		return 0, err
	}
	now := env.now()
	for _, id := range ids {
		if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state='unclear',ended_at=? WHERE release_id=? AND state='sending'", now, id); err != nil {
			return 0, err
		}
		res, err := db.ExecContext(ctx, "UPDATE team_release SET state='unclear',reason='AgentRelay 在一次调用的中途退出了，结果不明。只会用原请求编号查询结果，不会重发。',updated_at=? WHERE id=? AND state IN ('approved','running')", now, id)
		if err != nil {
			return 0, err
		}
		if n, _ := res.RowsAffected(); n == 1 {
			var task int64
			var code string
			_ = db.QueryRowContext(ctx, "SELECT task_id,code FROM team_release WHERE id=?", id).Scan(&task, &code)
			_ = releaseEvent(ctx, db, env, task, "release_unclear", "", code+" 在调用发布执行程序的中途 AgentRelay 退出了，结果不明。只会用原请求编号查询，不会重发写动作。")
		}
	}
	return len(ids), nil
}

// nextAction is the write action a release runs next ("" when none) and
// its attempt.
func nextAction(r *Release) (string, int) {
	order := releaseActionsOf(r.Plan)
	if r.Kind == "rollback" {
		order = []string{"rollback", "verify"}
	}
	last := map[string]*ReleaseStep{}
	for i := range r.Steps {
		last[r.Steps[i].Action] = &r.Steps[i]
	}
	for _, a := range order {
		s := last[a]
		switch {
		case s == nil:
			return a, 1
		case s.State == "not_run":
			return a, s.Attempt + 1
		case s.State != "done":
			return "", 0
		}
	}
	return "", 0
}

// expectBefore are the facts a step needs to find before it runs, and
// what the program must report back for it to count as done.
func expectBefore(r *Release, action string) (mainHead string, live *Build) {
	last := map[string]*ReleaseStep{}
	for i := range r.Steps {
		if r.Steps[i].State == "done" {
			last[r.Steps[i].Action] = &r.Steps[i]
		}
	}
	mainHead, live = r.Plan.MainHead, r.Plan.Live
	if m := last["merge"]; m != nil && m.Receipt != nil {
		mainHead = m.Receipt.MainHead
	}
	switch action {
	case "verify":
		if r.Kind == "rollback" {
			live = r.Plan.Previous
		} else {
			live = r.Plan.Build
		}
	}
	return mainHead, live
}

// receiptProblem says why a write action's answer is not the result it
// had to have ("" when it is).
func receiptProblem(r *Release, action string, a *releaseAns) string {
	switch action {
	case "merge":
		if !a.OK || a.State != "done" || a.MainHead != r.Plan.Commit {
			return fmt.Sprintf("合并的回执和预期不符：主分支应为 %s，回执是 %s（%s）", short(r.Plan.Commit), short(a.MainHead), stateWord(a))
		}
		if r.Plan.Tag != "" && a.Tag != r.Plan.Tag {
			got := a.Tag
			if got == "" {
				got = "没写"
			}
			return fmt.Sprintf("合并的回执里 tag 和预期不符：应为 %s，回执是 %s", r.Plan.Tag, got)
		}
	case "deploy", "rollback":
		want := r.Plan.Build
		if action == "rollback" {
			want = r.Plan.Previous
		}
		if !a.OK || (a.State != "done" && a.State != "accepted") || !a.Live.same(want) {
			return "部署的回执和预期不符：线上版本应为 " + want.String() + "，回执是 " + a.Live.String() + "（" + stateWord(a) + "）"
		}
	}
	return ""
}

func stateWord(a *releaseAns) string {
	w := map[string]string{"done": "已完成", "accepted": "平台已接收", "failed": "失败", "not_run": "没有执行", "unknown": "不明"}[a.State]
	if w == "" {
		w = "状态不明"
	}
	if a.Message != "" {
		w += "：" + a.Message
	}
	return w
}

// RunRelease runs the next step of an approved release, if any, and says
// whether it may go on (another step to run). It checks before each step
// that the program is the same and that the main branch, the version live
// and the build are what that step needs, and after it that the answer is
// the expected result. A write action is recorded before it is called and
// is never called again under the same attempt. No model is called.
func RunRelease(ctx context.Context, db *sql.DB, env Env, id int64) (more bool, err error) {
	r, err := releaseByID(ctx, db, id)
	if err != nil {
		return false, err
	}
	if r.State != "approved" && r.State != "running" {
		return false, nil
	}
	action, attempt := nextAction(r)
	if action == "" {
		return false, finishRelease(ctx, db, env, r)
	}
	if r.PauseAfter {
		return false, setRelease(ctx, db, env, r, "paused", "你要求暂停后续操作：没有开始「"+actionWord(action)+"」。已经生效的变化："+strings.Join(r.Done, "、")+"。", "release_paused")
	}
	c, err := ReleaseConfigOf(ctx, db, teamOfRelease(ctx, db, r.ID))
	if err != nil {
		return false, err
	}
	stop := func(why string) (bool, error) {
		return false, setRelease(ctx, db, env, r, "paused", why+"，停在「"+actionWord(action)+"」之前。已经生效的变化："+strings.Join(r.Done, "、")+"。", "release_paused")
	}
	if c == nil || c.SHA != r.ProgramSHA || c.Problem != "" {
		why := "发布执行程序的配置不见了"
		if c != nil && c.Problem != "" {
			why = strings.TrimSuffix(c.Problem, "。")
		} else if c != nil {
			why = "发布执行程序换了一个（SHA-256 从 " + short(r.ProgramSHA) + " 变成 " + short(c.SHA) + "）"
		}
		return stop(why)
	}
	// The facts this step needs, asked again (read-only).
	_, ans, err := freshFacts(ctx, env, db, r, c, action)
	if err != nil {
		return stop("没能向发布执行程序核对现状：" + err.Error())
	}
	mainHead, live := expectBefore(r, action)
	if r.Kind == "rollback" && action == "rollback" {
		live = r.Plan.Live
	}
	if d := planDiff(r, ans, mainHead, live); len(d) > 0 {
		return stop(strings.Join(d, "；"))
	}
	// Recorded before the call: a restart in between makes it unclear,
	// and it is never sent again under this attempt.
	reqCode := r.Code + "-" + map[string]string{"merge": "M", "deploy": "D", "verify": "V", "rollback": "R"}[action]
	if attempt > 1 {
		reqCode += strconv.Itoa(attempt)
	}
	now := env.now()
	res, err := db.ExecContext(ctx, "INSERT OR IGNORE INTO team_release_step(release_id,action,attempt,request,state,started_at) VALUES(?,?,?,?,'sending',?)", r.ID, action, attempt, reqCode, now)
	if err != nil {
		return false, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return false, nil // another caller has it
	}
	if r.State == "approved" {
		if _, err := db.ExecContext(ctx, "UPDATE team_release SET state='running',updated_at=? WHERE id=? AND state='approved'", now, r.ID); err != nil {
			return false, err
		}
	}
	var project string
	_ = db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", teamOfRelease(ctx, db, r.ID)).Scan(&project)
	expect := map[string]string{"main_head": mainHead}
	if live != nil {
		expect["live"] = live.ID
	}
	build := r.Plan.Build
	if r.Kind == "rollback" {
		build = r.Plan.Previous
	}
	req := releaseReq{Request: reqCode, Action: action, Env: r.Env, Project: project, Commit: r.Plan.Commit, Build: build, Expect: expect}
	if action == "merge" {
		req.Tag = r.Plan.Tag
	}
	if action == "deploy" {
		req.Items = r.Plan.Items
	}
	a, log, cerr := callProgram(ctx, env, c, req)
	end := env.now()
	var bad Invalid
	switch {
	case errors.As(cerr, &bad):
		if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state='failed',log=?,ended_at=? WHERE release_id=? AND action=? AND attempt=?", log, end, r.ID, action, attempt); err != nil {
			return false, err
		}
		r, _ = releaseByID(ctx, db, r.ID)
		return false, setRelease(ctx, db, env, r, "failed", actionWord(action)+"失败："+string(bad)+"已经生效的变化："+strings.Join(r.Done, "、")+"。", "release_failed")
	case cerr != nil:
		if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state='unclear',log=?,ended_at=? WHERE release_id=? AND action=? AND attempt=?", log, end, r.ID, action, attempt); err != nil {
			return false, err
		}
		r, _ = releaseByID(ctx, db, r.ID)
		return false, setRelease(ctx, db, env, r, "unclear", "已发送「"+actionWord(action)+"」请求（"+reqCode+"），"+strings.TrimPrefix(cerr.Error(), errUnclear.Error()+": ")+"，结果不明。只会用原请求编号查询结果，不会重发。", "release_unclear")
	}
	ab, _ := json.Marshal(a)
	state := "done"
	if a.State == "failed" || !a.OK && a.State != "done" {
		state = "failed"
	}
	if a.State == "unknown" {
		state = "unclear"
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state=?,receipt=?,log=?,ended_at=? WHERE release_id=? AND action=? AND attempt=?", state, string(ab), log, end, r.ID, action, attempt); err != nil {
		return false, err
	}
	r, err = releaseByID(ctx, db, r.ID)
	if err != nil {
		return false, err
	}
	return afterStep(ctx, db, env, r, action, a, state)
}

// afterStep decides what follows a step's answer.
func afterStep(ctx context.Context, db *sql.DB, env Env, r *Release, action string, a *releaseAns, state string) (bool, error) {
	switch {
	case state == "unclear":
		return false, setRelease(ctx, db, env, r, "unclear", "「"+actionWord(action)+"」的回执说结果不明。只会用原请求编号查询结果，不会重发。", "release_unclear")
	case action == "verify":
		if verifyPassed(a) {
			return false, finishRelease(ctx, db, env, r)
		}
		var failed []string
		for _, c := range a.Checks {
			if !c.Pass {
				failed = append(failed, c.Name+"："+c.Actual)
			}
		}
		why := "验证没有完成或没有检查项"
		if len(failed) > 0 {
			why = strings.Join(failed, "；")
		}
		if r.Kind == "rollback" {
			return false, setRelease(ctx, db, env, r, "manual", "回滚后的恢复检查没有通过（"+why+"），转人工接管：AgentRelay 不再发出任何动作。", "release_manual")
		}
		return false, setRelease(ctx, db, env, r, "verify_failed", "上线验证没有通过："+why+"。已暂停后续操作，新版本仍在线；可以查看回滚方案或人工接管。", "release_verify_failed")
	case state == "failed":
		return false, setRelease(ctx, db, env, r, "failed", actionWord(action)+"失败（"+stateWord(a)+"）。已经生效的变化："+strings.Join(r.Done, "、")+"。不会进入下一步。", "release_failed")
	}
	if p := receiptProblem(r, action, a); p != "" {
		return false, setRelease(ctx, db, env, r, "failed", p+"。已经生效的变化："+strings.Join(r.Done, "、")+"。不会进入下一步。", "release_failed")
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_release SET state='running',reason='',updated_at=? WHERE id=? AND state IN ('approved','running')", env.now(), r.ID); err != nil {
		return false, err
	}
	_ = releaseEvent(ctx, db, env, r.Task, "release_step", "", fmt.Sprintf("%s：%s完成（%s），回执和预期一致。", r.Code, actionWord(action), stateWord(a)))
	return true, nil
}

// finishRelease ends a release whose steps are all done.
func finishRelease(ctx context.Context, db *sql.DB, env Env, r *Release) error {
	if r.Kind == "rollback" {
		if parent, err := releaseByID(ctx, db, r.Parent); err == nil {
			_ = setRelease(ctx, db, env, parent, "rolled_back", "已由回滚计划 "+r.Code+" 恢复到 "+r.Plan.Previous.String()+"。", "release_rolled_back")
		}
		return setRelease(ctx, db, env, r, "rolled_back", "已恢复 "+r.Plan.Previous.String()+"，恢复检查通过。数据库、代码合并都没有恢复或撤销，也没有自动重新上线。", "release_rolled_back")
	}
	if r.Plan.mergeOnly() {
		return setRelease(ctx, db, env, r, "live", "已合进 main"+tagWords(r.Plan)+"。这次你没有勾选打包或部署，线上版本没变。本次授权已用完。", "release_live")
	}
	if !r.Tiers[0] || !r.Tiers[1] || !r.Tiers[2] {
		return setRelease(ctx, db, env, r, "verify_failed", "平台已接收、版本已生效、验证已通过三项没有全部确认，不宣告上线。", "release_verify_failed")
	}
	return setRelease(ctx, db, env, r, "live", "已上线："+r.Plan.Build.String()+" 已生效，上线验证全部通过。本次授权已用完。", "release_live")
}

// setRelease moves a release to state with reason, once (a release that
// moved on meanwhile is left alone), and records the event. The hold on
// the environment ends with the release (a failed verification keeps it
// for the rollback).
func setRelease(ctx context.Context, db *sql.DB, env Env, r *Release, state, reason, ev string) error {
	held := 0
	if releaseOpen[state] {
		held = 1
	}
	res, err := db.ExecContext(ctx, "UPDATE team_release SET state=?,reason=?,held=CASE WHEN ?=0 THEN 0 ELSE held END,pause_after=0,updated_at=? WHERE id=? AND state=?",
		state, reason, held, env.now(), r.ID, r.State)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return nil
	}
	return releaseEvent(ctx, db, env, r.Task, ev, "", r.Code+"："+reason)
}

func actionWord(a string) string {
	return map[string]string{"merge": "合并", "deploy": "部署", "verify": "上线验证", "rollback": "回滚应用", "plan": "核对计划", "status": "查询结果"}[a]
}

// ReleaseAct is an owner action on a release: pause (暂停后续操作), status
// (只查询执行结果), reconfirm (重新确认后执行: only after status said not
// run), manual (人工接管, with Note: the owner's record, marked as such) or
// rollback (查看回滚方案: makes the rollback plan).
type ReleaseAct struct {
	Release int64  `json:"release"`
	Kind    string `json:"kind"`
	Note    string `json:"note"`
	Request string `json:"request"`
	Owner   bool   `json:"-"`
	Channel string `json:"-"`
}

// ActRelease applies an owner action on a release. No write action is
// ever called from here: status is read-only, reconfirm only lets the
// runner run the step not run, a rollback plan is a plan.
func ActRelease(ctx context.Context, db *sql.DB, env Env, teamID int64, a ReleaseAct) (Decided, error) {
	if !requestRE.MatchString(a.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	r, err := releaseOfTeam(ctx, db, teamID, a.Release)
	if err != nil {
		return Decided{}, err
	}
	var seen int64
	if db.QueryRowContext(ctx, "SELECT id FROM team_event WHERE source_event=?", a.Request).Scan(&seen) == nil {
		return Decided{Done: true, Text: "这次操作之前已经做过了，没有再做。"}, nil
	}
	if !a.Owner && a.Kind != "status" {
		return Decided{Text: "只有绑定的本人能做这一步，这次没有生效。"}, nil
	}
	switch a.Kind {
	case "pause":
		res, err := db.ExecContext(ctx, "UPDATE team_release SET pause_after=1,updated_at=? WHERE id=? AND state IN ('approved','running')", env.now(), r.ID)
		if err != nil {
			return Decided{}, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return Decided{Text: r.Code + " 现在是「" + r.Label + "」，没有可以暂停的后续操作。"}, nil
		}
		text := "你要求暂停 " + r.Code + " 的后续操作：正在进行的这一步结束后停下，不开始下一步。已经生效的变化：" + strings.Join(r.Done, "、") + "。"
		return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_pause", a.Request, text)
	case "status":
		return queryStatus(ctx, db, env, r, a.Request)
	case "reconfirm":
		if r.State != "reconfirm" {
			return Decided{Text: "只有查询确认「没有执行」之后才能重新确认。"}, nil
		}
		res, err := db.ExecContext(ctx, "UPDATE team_release SET state='running',reason='',updated_at=? WHERE id=? AND state='reconfirm'", env.now(), r.ID)
		if err != nil {
			return Decided{}, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return Decided{Text: "这一步已经有了新的进展，这次没有执行。"}, nil
		}
		text := "你重新确认了 " + r.Code + "：发布执行程序确认上一个请求没有执行，用新的请求编号再执行一次；执行前照样重新核对现状。"
		return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_reconfirm", a.Request, text)
	case "manual":
		note := strings.TrimSpace(a.Note)
		if utf8.RuneCountInString(note) > 1000 || !printable(strings.ReplaceAll(note, "\n", " ")) {
			return Decided{}, Invalid("记录最多 1000 个字。")
		}
		res, err := db.ExecContext(ctx, `UPDATE team_release SET state='manual',held=0,manual_note=CASE WHEN ?<>'' THEN ? ELSE manual_note END,reason=?,updated_at=?
 WHERE id=? AND state IN ('paused','unclear','reconfirm','failed','verify_failed','blocked','manual','plan')`, note, note, "你选择了人工接管：AgentRelay 不再为这次发布发出任何动作。", env.now(), r.ID)
		if err != nil {
			return Decided{}, err
		}
		if n, _ := res.RowsAffected(); n != 1 {
			return Decided{Text: r.Code + " 现在是「" + r.Label + "」，不能转人工接管。"}, nil
		}
		text := "你接管了 " + r.Code + "：AgentRelay 不再为它发出任何动作。"
		if note != "" {
			text += "你记录的结果（人工来源）：" + clipRunes(oneLine(note), 200)
		}
		return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_manual", a.Request, text)
	case "rollback":
		return planRollback(ctx, db, env, r, a.Request)
	}
	return Decided{}, Invalid("无法识别这项操作。")
}

// queryStatus asks the program, with the original request code, what
// became of the step whose outcome is unknown: done goes on from the next
// step; not run lets the owner reconfirm; anything else stays unclear,
// with 人工接管.
func queryStatus(ctx context.Context, db *sql.DB, env Env, r *Release, request string) (Decided, error) {
	if r.State != "unclear" {
		return Decided{Text: r.Code + " 现在不是「待核对」，不用查询。"}, nil
	}
	var step *ReleaseStep
	for i := range r.Steps {
		if r.Steps[i].State == "unclear" {
			step = &r.Steps[i]
		}
	}
	if step == nil {
		return Decided{Text: "找不到结果不明的那一步。"}, nil
	}
	c, err := ReleaseConfigOf(ctx, db, teamOfRelease(ctx, db, r.ID))
	if err != nil {
		return Decided{}, err
	}
	if c == nil || c.Problem != "" || c.SHA != r.ProgramSHA {
		return Decided{Text: "发布执行程序和批准时不一样了，没有查询。请到发布平台核实，或选择人工接管。"}, nil
	}
	n := 0
	for _, s := range r.Steps {
		if s.Action == "status" {
			n++
		}
	}
	code := fmt.Sprintf("%s-S%d", step.Request, n+1)
	now := env.now()
	if _, err := db.ExecContext(ctx, "INSERT INTO team_release_step(release_id,action,attempt,request,state,started_at) VALUES(?,'status',?,?,'sending',?)", r.ID, n+1, code, now); err != nil {
		return Decided{}, err
	}
	a, log, cerr := callProgram(ctx, env, c, releaseReq{Request: code, Action: "status", Of: step.Request, Env: r.Env, Expect: map[string]string{}})
	ab := []byte("{}")
	if a != nil {
		ab, _ = json.Marshal(a)
	}
	st := "done"
	if cerr != nil {
		st = "failed"
	}
	if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state=?,receipt=?,log=?,ended_at=? WHERE release_id=? AND action='status' AND attempt=?", st, string(ab), log, env.now(), r.ID, n+1); err != nil {
		return Decided{}, err
	}
	if cerr != nil || a == nil || (a.State != "done" && a.State != "not_run" && a.State != "accepted" && a.State != "failed") {
		text := "用原请求编号 " + step.Request + " 查询后仍然确认不了结果。请到发布平台核实后交由人工接管；AgentRelay 不会重发。"
		return Decided{Text: text}, releaseEvent(ctx, db, env, r.Task, "release_status", request, text)
	}
	switch a.State {
	case "not_run":
		if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state='not_run' WHERE id=?", step.ID); err != nil {
			return Decided{}, err
		}
		r2, _ := releaseByID(ctx, db, r.ID)
		text := "发布执行程序确认 " + step.Request + " 没有执行。需要你重新确认后，才会用新的请求编号执行「" + actionWord(step.Action) + "」。"
		return Decided{Done: true, Text: text}, setRelease(ctx, db, env, r2, "reconfirm", text, "release_status")
	default:
		// Done (or failed) after all: the answer is the step's receipt.
		st := "done"
		if a.State == "failed" {
			st = "failed"
		}
		rb, _ := json.Marshal(a)
		if _, err := db.ExecContext(ctx, "UPDATE team_release_step SET state=?,receipt=?,ended_at=? WHERE id=?", st, string(rb), env.now(), step.ID); err != nil {
			return Decided{}, err
		}
		if _, err := db.ExecContext(ctx, "UPDATE team_release SET state='running' WHERE id=? AND state='unclear'", r.ID); err != nil {
			return Decided{}, err
		}
		r2, err := releaseByID(ctx, db, r.ID)
		if err != nil {
			return Decided{}, err
		}
		more, err := afterStep(ctx, db, env, r2, step.Action, a, st)
		if err != nil {
			return Decided{}, err
		}
		r3, _ := releaseByID(ctx, db, r.ID)
		text := "用原请求编号 " + step.Request + " 查到：「" + actionWord(step.Action) + "」" + stateWord(a) + "。"
		if more {
			text += "从下一步接着做。"
		} else {
			text += r3.Code + " 现在是「" + r3.Label + "」。"
		}
		return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_status", request, text)
	}
}

// planRollback makes the rollback plan of a release whose verification
// failed (R-…-B): its own plan, approved on its own. The program must
// report the version live (the release's build), a known good older
// build and that the data is compatible; anything it cannot show makes
// the plan blocked (转人工接管): nothing can run it.
func planRollback(ctx context.Context, db *sql.DB, env Env, r *Release, request string) (Decided, error) {
	if r.Kind != "release" || (r.State != "verify_failed" && r.State != "failed") {
		return Decided{Text: "只有验证失败或部分完成的发布才有回滚方案。"}, nil
	}
	var existing int64
	if db.QueryRowContext(ctx, "SELECT id FROM team_release WHERE parent=? AND state NOT IN ('void','cancelled')", r.ID).Scan(&existing) == nil {
		rb, _ := releaseByID(ctx, db, existing)
		return Decided{Done: true, Text: "回滚方案 " + rb.Code + " 已经有了（" + rb.Label + "）。"}, nil
	}
	c, err := ReleaseConfigOf(ctx, db, teamOfRelease(ctx, db, r.ID))
	if err != nil {
		return Decided{}, err
	}
	var n int
	_ = db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_release WHERE parent=?", r.ID).Scan(&n)
	code := r.Code + "-B"
	if n > 0 {
		code += strconv.Itoa(n + 1)
	}
	rb := &Release{ID: 0, Code: code, Kind: "rollback", Env: r.Env, Plan: ReleasePlan{Commit: r.Plan.Commit}}
	var why []string
	var ans *releaseAns
	if c == nil || c.Problem != "" || c.SHA != r.ProgramSHA {
		why = append(why, "发布执行程序和批准时不一样了")
	} else {
		var project string
		_ = db.QueryRowContext(ctx, "SELECT project FROM ai_team WHERE id=?", teamOfRelease(ctx, db, r.ID)).Scan(&project)
		var log string
		ans, log, err = callProgram(ctx, env, c, releaseReq{Request: code + "-P", Action: "plan", For: "rollback", Env: r.Env, Project: project, Commit: r.Plan.Commit, Expect: map[string]string{}})
		_ = log
		switch {
		case err != nil:
			why = append(why, "发布执行程序没有给出回滚方案")
		default:
			if !ans.Live.same(r.Plan.Build) {
				why = append(why, "当前线上版本 "+ans.Live.String()+" 不是这次发布的 "+r.Plan.Build.String())
			}
			if ans.Previous == nil || ans.Previous.ID == "" {
				why = append(why, "没有已知可用的旧包")
			}
			if ans.Compatible == nil || !*ans.Compatible {
				why = append(why, "证明不了数据兼容（可能需要迁移）")
			}
		}
	}
	plan := ReleasePlan{Project: r.Plan.Project, Env: r.Env, Production: r.Production, Impact: r.Plan.Impact, Commit: r.Plan.Commit, Target: r.Plan.Target,
		Actions: []string{"rollback", "verify"}, Verify: "回滚后检查线上版本和服务", Recover: "只恢复应用版本；不恢复数据库、不撤销合并、不自动重新上线"}
	if ans != nil {
		plan.MainHead, plan.Live, plan.Previous, plan.Build = ans.MainHead, ans.Live, ans.Previous, ans.Previous
		plan.Compatible = ans.Compatible != nil && *ans.Compatible
		if v := clipRunes(oneLine(ans.Verify), 200); v != "" {
			plan.Verify = v
		}
	}
	state, reason := "plan", ""
	if len(why) > 0 {
		state, reason = "blocked", strings.Join(why, "；")+"，不能自动回滚，转人工接管。回滚执行次数为零。"
	}
	sha := ""
	if c != nil {
		sha = c.SHA
	}
	digest := planDigest(plan, sha)
	b, _ := json.Marshal(plan)
	now := env.now()
	res, err := db.ExecContext(ctx, `INSERT INTO team_release(task_id,team_id,code,kind,parent,env,production,commit_sha,target,plan,digest,program_sha,expires_at,state,reason,created_at,updated_at)
 VALUES(?,?,?,'rollback',?,?,?,?,?,?,?,?,?,?,?,?,?)`, r.Task, teamOfRelease(ctx, db, r.ID), code, r.ID, r.Env, r.Production, r.Plan.Commit, r.Plan.Target, string(b), digest, sha,
		now+PlanValid.Milliseconds(), state, reason, now, now)
	if err != nil {
		return Decided{}, err
	}
	id, _ := res.LastInsertId()
	if ans != nil {
		ab, _ := json.Marshal(ans)
		_, _ = db.ExecContext(ctx, "INSERT INTO team_release_step(release_id,action,request,state,receipt,started_at,ended_at) VALUES(?,'plan',?,'done',?,?,?)", id, code+"-P", string(ab), now, now)
	}
	rb.ID = id
	text := "生成了回滚方案 " + code + "：恢复到 " + plan.Previous.String() + "，只恢复应用版本。要你单独确认，原发布授权不能用来回滚。"
	if state == "blocked" {
		text = "回滚方案 " + code + " 不能自动执行：" + reason
	}
	return Decided{Done: true, Text: text}, releaseEvent(ctx, db, env, r.Task, "release_rollback_plan", request, text)
}

// ReleaseByID reads a release with its steps.
func ReleaseByID(ctx context.Context, q querier, id int64) (*Release, error) {
	return releaseByID(ctx, q, id)
}

// tagWords is「、打 tag v1.2.0」, or "" when there is no tag.
func tagWords(p ReleasePlan) string {
	if p.Tag == "" {
		return ""
	}
	return "、打 tag " + p.Tag
}

// itemWords says what a plan packages and deploys (打鸿蒙包、部署服务端), or
// that it does neither.
func itemWords(p ReleasePlan) string {
	var names []string
	for _, it := range p.Offered {
		for _, id := range p.Items {
			if id == it.ID {
				names = append(names, it.Name)
			}
		}
	}
	if len(names) == 0 {
		return "这次不打包、不部署"
	}
	return "还要" + strings.Join(names, "、") + "，再做上线验证"
}

// ItemsIn is the owner's ticks of a release plan's items (勾选打包和部署).
type ItemsIn struct {
	Release int64    `json:"release"`
	Items   []string `json:"items"`
	Request string   `json:"request"`
	Owner   bool     `json:"-"`
}

// SetReleaseItems changes which of the offered items a plan waiting for
// the owner does: the plan's steps and digest change with them, so a
// button made for the plan before (a phone card) no longer approves it.
// Only the project's owner, only before the approval.
func SetReleaseItems(ctx context.Context, db *sql.DB, env Env, teamID int64, in ItemsIn) (Decided, error) {
	if !requestRE.MatchString(in.Request) {
		return Decided{}, Invalid("请求无效，请刷新页面后重试。")
	}
	if !in.Owner {
		return Decided{Text: "只有绑定的本人能改发布计划。"}, nil
	}
	r, err := releaseOfTeam(ctx, db, teamID, in.Release)
	if err != nil {
		return Decided{}, err
	}
	if r.Kind != "release" || r.State != "plan" || r.Plan.Auto {
		return Decided{Text: r.Code + " 现在是「" + r.Label + "」，不能再改打包和部署。"}, nil
	}
	if len(r.Plan.Offered) == 0 {
		return Decided{Text: "发布执行程序没有给出可以勾选的打包和部署项。"}, nil
	}
	want := map[string]bool{}
	for _, id := range in.Items {
		want[id] = true
	}
	var items []string
	for _, it := range r.Plan.Offered {
		if want[it.ID] {
			items = append(items, it.ID)
			delete(want, it.ID)
		}
	}
	if len(want) > 0 {
		return Decided{}, Invalid("勾选的项不在这份计划里，请刷新。")
	}
	plan := r.Plan
	plan.Items = items
	plan.Actions = releaseActionsOf(plan)
	digest := planDigest(plan, r.ProgramSHA)
	if digest == r.Digest {
		return Decided{Done: true, Text: "勾选没有变化。"}, nil
	}
	b, _ := json.Marshal(plan)
	now := env.now()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return Decided{}, err
	}
	defer tx.Rollback()
	res, err := tx.ExecContext(ctx, "UPDATE team_release SET plan=?,digest=?,updated_at=? WHERE id=? AND state='plan' AND digest=?", string(b), digest, now, r.ID, r.Digest)
	if err != nil {
		return Decided{}, err
	}
	if n, _ := res.RowsAffected(); n != 1 {
		return Decided{Text: r.Code + " 刚刚变了，请刷新后再勾选。"}, nil
	}
	text := fmt.Sprintf("你改了 %s 的勾选：合进 main%s，%s。之前的批准按钮不再生效。", r.Code, tagWords(plan), itemWords(plan))
	if _, err := tx.ExecContext(ctx, "UPDATE team_task SET revision=revision+1,updated_at=? WHERE id=?", now, r.Task); err != nil {
		return Decided{}, err
	}
	if err := event(ctx, tx, r.Task, 0, 0, "release_items", in.Request, text, now); err != nil {
		return Decided{}, err
	}
	if err := tx.Commit(); err != nil {
		return Decided{}, err
	}
	return Decided{Done: true, Text: text}, nil
}

// maxAutoHeads is how many branch heads AutoRelease looks at.
const maxAutoHeads = 5

// AutoRelease merges and tags a need assessed 建议上线 by itself when its
// team's 发布前要我看 is off: the newest local branch head whose changes are
// exactly the assessed version's is planned (merge and tag only, never
// package or deploy) and approved under the channel auto; the runner then
// runs it as any approved release. Once per assessment: what it did, or
// why it did not (no matching commit, no release program…), is one
// auto_release event of that step, and the need waits for the owner as
// before. Done reports a release approved.
func AutoRelease(ctx context.Context, db *sql.DB, env Env, task int64) (Decided, error) {
	w, err := load(ctx, db, task)
	if err != nil || w.SourceKind != "need" {
		return Decided{}, err
	}
	g, err := GatesOf(ctx, db, w.TeamID)
	if err != nil || g.Release {
		return Decided{}, err
	}
	w, err = GetWork(ctx, db, w.TeamID, task, env.Handoff)
	if err != nil {
		return Decided{}, err
	}
	a := w.Assessment
	if a == nil || a.Verdict != "release" {
		return Decided{}, nil
	}
	var seen int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_event WHERE task_id=? AND step_id=? AND kind='auto_release'", task, a.Step).Scan(&seen); err != nil || seen > 0 {
		return Decided{}, err
	}
	var open int
	if err := db.QueryRowContext(ctx, "SELECT COUNT(*) FROM team_release WHERE task_id=? AND state NOT IN ('void','cancelled')", task).Scan(&open); err != nil {
		return Decided{}, err
	}
	note := func(text string, done bool) (Decided, error) {
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			return Decided{}, err
		}
		defer tx.Rollback()
		if err := event(ctx, tx, task, a.Step, 0, "auto_release", "", text, env.now()); err != nil {
			return Decided{}, err
		}
		return Decided{Done: done, Text: text}, tx.Commit()
	}
	const off = "发布前要我看关着，"
	if open > 0 {
		return note(off+"但这个需求已经有发布计划了，没有再自动合并。", false)
	}
	if p := ReleaseReady(ctx, db, w, a); p != "" {
		return note(off+"但没能自动合进 main："+p+"等你在需求页准备发布。", false)
	}
	c, _ := ReleaseConfigOf(ctx, db, w.TeamID)
	renv := c.Envs[0]
	for _, e := range c.Envs {
		if !e.Production {
			renv = e
			break
		}
	}
	if env.Heads == nil {
		return note(off+"但读不到项目的 git 分支，没法找到已验收的提交。等你在需求页准备发布。", false)
	}
	heads, err := env.Heads(ctx, maxAutoHeads)
	if err != nil {
		return note(off+"但读不到项目的 git 分支，没法找到已验收的提交。等你在需求页准备发布。", false)
	}
	n, err := releaseCount(ctx, db, task)
	if err != nil {
		return Decided{}, err
	}
	commit := ""
	for _, h := range heads {
		if !fullCommitRE.MatchString(h) {
			continue
		}
		if _, sum, err := commitAgainst(ctx, env, db, w, a, h, fmt.Sprintf("R-%d-%d", task, n+1)); err == nil && sum == a.Target {
			commit = h
			break
		}
	}
	if commit == "" {
		return note(fmt.Sprintf(off+"但最近 %d 个分支的最新提交里，没有和评估版本（%s）一致的。请把这一版提交到一个分支，再在需求页准备发布。", len(heads), a.TargetName), false)
	}
	p, err := PlanRelease(ctx, db, env, w.TeamID, PlanIn{Task: task, Commit: commit, Env: renv.Name, Request: fmt.Sprintf("auto-plan-%d", a.Step), auto: true})
	if err != nil {
		return Decided{}, err
	}
	if p.Release == nil {
		return note(off+"但没能生成发布计划："+p.Text+"等你在需求页准备发布。", false)
	}
	d, err := ApproveRelease(ctx, db, env, w.TeamID, Approve{Release: p.Release.ID, Digest: p.Release.Digest, Request: fmt.Sprintf("auto-ok-%d", a.Step), Owner: true, Channel: "auto"})
	if err != nil {
		return Decided{}, err
	}
	if !d.Done {
		return note(off+"但没能自动批准 "+p.Release.Code+"："+d.Text, false)
	}
	return note(fmt.Sprintf(off+"评估是「建议上线」，找到了一致的提交 %s，自动合进 main%s，不打包、不部署。", short(commit), tagWords(p.Release.Plan)), true)
}
