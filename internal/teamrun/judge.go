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
// reading is graded by the policy (credentials stay out); writing and
// deleting are allowed only for the report the package names and the
// temporary and cache folders; any command or tool the policy would ask
// the owner about (pushes, merges, deploys, uploads, deleting outside the
// workspace, sudo, passwords and keys, AgentRelay itself) is declined. A
// team dispatch never waits for an approval and never uses the owner's
// 完全权限 or 「直接做」 groups.
type judge struct {
	pol      *policy.Policy
	report   string   // absolute path of the only file it may write
	writable []string // temporary and cache folders

	mu      sync.Mutex
	refused int
}

const (
	msgOnlyReport = "这一步没有执行：AI 团队的独立验收只能写验收报告 %s，不改业务代码和其他文件。不要绕过，需要改的写进报告。"
	msgNotAllowed = "这一步没有执行：AI 团队的任务不做「%s」这类操作，也不会等主人确认。不要再尝试，把需要做的写进报告。"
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
	if path == "" || strings.HasPrefix(path, "~") {
		return false
	}
	if !filepath.IsAbs(path) {
		if cwd == "" || !filepath.IsAbs(cwd) {
			return false
		}
		path = filepath.Join(cwd, path)
	}
	path = resolve(filepath.Clean(path))
	if path == resolve(j.report) {
		return true
	}
	for _, w := range j.writable {
		if w == "" {
			continue
		}
		w = resolve(w)
		if rel, err := filepath.Rel(w, path); err == nil && filepath.IsLocal(rel) && rel != "." {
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
