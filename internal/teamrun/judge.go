package teamrun

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// judge is the team's own permission for one dispatch of an acceptance:
// reading is graded by the policy (credentials stay out); when the session
// was opened on a folder that contains the project, the file tools also
// may not read what is in that folder outside the project, the handoff
// folder and the inbox and temporary and cache folders (the other
// projects there); writing and
// deleting are allowed only for the report the package names and the
// temporary and cache folders; any command or tool the policy would ask
// the owner about (pushes, merges, deploys, uploads, deleting outside the
// workspace, sudo, passwords and keys, AgentRelay itself) is declined. A
// team dispatch never waits for an approval and never uses the owner's
// 完全权限 or 「直接做」 groups.
type judge struct {
	pol *policy.Policy
	// rebuild makes the policy for the session once it is known (a new
	// 专属会话): its output logs become readable.
	rebuild  func(sid string) (*policy.Policy, error)
	sid      string
	report   string   // absolute path of the only file it may write
	project  string   // the project, named in the refusal
	writable []string // temporary and cache folders
	// kept is the copy of the commit under review: its files are not the
	// file tools' to write or delete, nor is it or a folder containing it
	// to delete, even when it lies in a writable folder.
	kept []string
	// roots are folders the file tools may write in but never delete as a
	// whole (a need's step folder, the developer's copy).
	roots []string
	// session is the folder the CLI runs in when it contains the project
	// ("" when the CLI runs in the project): reads inside it are limited to
	// readable; reads anywhere else are graded as in any other dispatch.
	session  string
	readable []string
	home     string // the owner's home, for "~/" paths

	// res holds the devices for run (task code): a command for a kind of
	// device another member holds is declined. Nil: no coordination.
	res  *resources
	run  int64
	code string

	// only replaces the refusal of a write (a long-term team's check).
	only string

	mu      sync.Mutex
	refused int
}

const (
	msgOnlyReport  = "这一步没有执行：AI 团队的独立验收只能写验收报告 %s，不改业务代码和其他文件。不要绕过，需要改的写进报告。"
	msgNotAllowed  = "这一步没有执行：AI 团队的任务不做「%s」这类操作，也不会等用户确认。不要再尝试，把需要做的写进报告。"
	msgOnlyFolder  = "这一步没有执行：AI 团队这一步只能写 %s 里的文件，不改项目工作区和其他文件，也不删除这个文件夹本身。不要绕过，需要的写进报告。"
	msgOnlyRead    = "这一步没有执行：长期团队的定期检查只读不改，不写项目里的文件。临时文件写到 $TMPDIR；要改的写进汇报的建议里。"
	msgOnlyProject = "这一步没有执行：AI 团队的任务只在项目 %s 里工作，不读项目以外的文件（交接目录里的任务包和送验材料除外）。"
)

func (j *judge) decide(_ context.Context, ar executor.ActionRequest) executor.Judgement {
	a := ar.Action
	switch a.Kind {
	case policy.KindWrite, policy.KindDelete:
		refuse := strings.Replace(msgOnlyReport, "%s", j.report, 1)
		if len(j.roots) > 0 {
			refuse = strings.Replace(msgOnlyFolder, "%s", strings.Join(j.roots, "、"), 1)
		}
		if j.only != "" {
			refuse = j.only
		}
		if len(a.Paths) == 0 {
			return j.no(refuse)
		}
		for _, p := range a.Paths {
			if !j.mayWrite(a.Cwd, p) || a.Kind == policy.KindDelete && j.holdsKept(a.Cwd, p) {
				return j.no(refuse)
			}
		}
		return executor.Judgement{Verdict: executor.Accept}
	case policy.KindRead:
		for _, p := range a.Paths {
			if j.otherProject(a.Cwd, p) {
				return j.no(strings.Replace(msgOnlyProject, "%s", j.project, 1))
			}
		}
	}
	j.mu.Lock()
	pol := j.pol
	j.mu.Unlock()
	d := pol.Decide(a)
	if d.Level == policy.Allow {
		if a.Kind == policy.KindCommand && j.res != nil {
			if kind, who := j.res.device(j.run, j.code, a.Command); who != "" {
				return j.no(fmt.Sprintf(msgDeviceBusy, kind, who))
			}
		}
		return executor.Judgement{Verdict: executor.Accept}
	}
	return j.no(strings.Replace(msgNotAllowed, "%s", policy.RuleTitle(d.Rule), 1))
}

// setSession gives the policy the session's output logs when the session
// is new to it. A policy that cannot be made keeps the one before.
func (j *judge) setSession(sid string) {
	j.mu.Lock()
	defer j.mu.Unlock()
	if sid == "" || sid == j.sid || j.rebuild == nil {
		return
	}
	if p, err := j.rebuild(sid); err == nil {
		j.pol, j.sid = p, sid
	}
}

func (j *judge) no(msg string) executor.Judgement {
	j.mu.Lock()
	j.refused++
	j.mu.Unlock()
	return executor.Judgement{Verdict: executor.Decline, Message: msg}
}

// mayWrite reports whether path (absolute, or relative to cwd) is the
// report or inside a writable folder, links resolved.
func (j *judge) mayWrite(cwd, path string) bool {
	p := abs(cwd, path)
	if p == "" {
		return false
	}
	if p == resolve(j.report) {
		return true
	}
	if inside(j.kept, p, true) {
		return false
	}
	return inside(j.writable, p, false)
}

// holdsKept reports whether deleting path (absolute, or relative to cwd)
// would remove the copy of the commit under review: path contains it.
// A path that cannot be known does.
func (j *judge) holdsKept(cwd, path string) bool {
	p := abs(cwd, path)
	if p == "" {
		return len(j.kept)+len(j.roots) > 0
	}
	for _, k := range append(append([]string(nil), j.kept...), j.roots...) {
		if k != "" && inside([]string{p}, resolve(k), true) {
			return true
		}
	}
	return false
}

// abs is path made absolute against cwd, clean, links resolved; "" when
// it cannot be known.
func abs(cwd, path string) string {
	if path == "" || strings.HasPrefix(path, "~") {
		return ""
	}
	if !filepath.IsAbs(path) {
		if cwd == "" || !filepath.IsAbs(cwd) {
			return ""
		}
		path = filepath.Join(cwd, path)
	}
	return resolve(filepath.Clean(path))
}

// otherProject reports whether reading path (absolute, "~/", or relative
// to cwd) is refused because it is in the session's folder, outside the
// project and the other folders it may read. A path that cannot be made
// absolute is refused too. Paths are compared by lower case, so a
// differently written name of the same folder is no way around it.
func (j *judge) otherProject(cwd, path string) bool {
	if j.session == "" {
		return false
	}
	if path == "~" || strings.HasPrefix(path, "~/") {
		if j.home == "" {
			return true
		}
		path = filepath.Join(j.home, path[1:])
	}
	p := abs(cwd, path)
	if p == "" {
		return true
	}
	return foldInside(resolve(j.session), p) && !inside(j.readable, p, true)
}

// foldInside reports whether p is root or below it, ignoring case.
func foldInside(root, p string) bool {
	rel, err := filepath.Rel(strings.ToLower(root), strings.ToLower(p))
	return err == nil && (rel == "." || filepath.IsLocal(rel))
}

// inside reports whether p is below one of roots (self: or one of them).
func inside(roots []string, p string, self bool) bool {
	for _, w := range roots {
		if w == "" {
			continue
		}
		rel, err := filepath.Rel(resolve(w), p)
		if err == nil && ((filepath.IsLocal(rel) && rel != ".") || (self && rel == ".")) {
			return true
		}
	}
	return false
}

// resolve is path with the links of its existing parent folders resolved
// (the file itself may not exist yet).
func resolve(path string) string {
	if real, err := filepath.EvalSymlinks(path); err == nil {
		return real
	}
	dir, base := filepath.Dir(path), filepath.Base(path)
	if dir == path {
		return path
	}
	return filepath.Join(resolve(dir), base)
}
