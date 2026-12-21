package teamrun

import (
	"context"
	"path/filepath"
	"strings"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// judge is the team's own permission for one dispatch of an acceptance:
// reading is limited to the project, the handoff folder, the inbox and
// the temporary and cache folders (a session opened on a folder that
// contains the project must not read the other projects there), and
// graded by the policy (credentials stay out); writing and
// deleting are allowed only for the report the package names and the
// temporary and cache folders; any command or tool the policy would ask
// the owner about (pushes, merges, deploys, uploads, deleting outside the
// workspace, sudo, passwords and keys, AgentRelay itself) is declined. A
// team dispatch never waits for an approval and never uses the owner's
// 完全权限 or 「直接做」 groups.
type judge struct {
	pol      *policy.Policy
	report   string   // absolute path of the only file it may write
	project  string   // the project, named in the refusal
	writable []string // temporary and cache folders
	readable []string // folders it may read; nil: anywhere

	mu      sync.Mutex
	refused int
}

const (
	msgOnlyReport  = "这一步没有执行：AI 团队的独立验收只能写验收报告 %s，不改业务代码和其他文件。不要绕过，需要改的写进报告。"
	msgNotAllowed  = "这一步没有执行：AI 团队的任务不做「%s」这类操作，也不会等主人确认。不要再尝试，把需要做的写进报告。"
	msgOnlyProject = "这一步没有执行：AI 团队的任务只在项目 %s 里工作，不读项目以外的文件（交接目录里的任务包和送验材料除外）。"
)

func (j *judge) decide(_ context.Context, ar executor.ActionRequest) executor.Judgement {
	a := ar.Action
	switch a.Kind {
	case policy.KindWrite, policy.KindDelete:
		if len(a.Paths) == 0 {
			return j.no(strings.Replace(msgOnlyReport, "%s", j.report, 1))
		}
		for _, p := range a.Paths {
			if !j.mayWrite(a.Cwd, p) {
				return j.no(strings.Replace(msgOnlyReport, "%s", j.report, 1))
			}
		}
		return executor.Judgement{Verdict: executor.Accept}
	case policy.KindRead:
		for _, p := range a.Paths {
			if !j.within(j.readable, a.Cwd, p) {
				return j.no(strings.Replace(msgOnlyProject, "%s", j.project, 1))
			}
		}
	}
	d := j.pol.Decide(a)
	if d.Level == policy.Allow {
		return executor.Judgement{Verdict: executor.Accept}
	}
	return j.no(strings.Replace(msgNotAllowed, "%s", policy.RuleTitle(d.Rule), 1))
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
	return inside(j.writable, p, false)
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

// within reports whether path (absolute, or relative to cwd) is one of
// roots or below one; nil roots allow anywhere.
func (j *judge) within(roots []string, cwd, path string) bool {
	if roots == nil {
		return true
	}
	p := abs(cwd, path)
	return p != "" && inside(roots, p, true)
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
