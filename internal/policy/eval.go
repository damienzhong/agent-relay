package policy

import "path/filepath"

// eval accumulates the strictest hit while one action is graded.
type eval struct {
	p    *Policy
	cwd  string // starting directory; "" when unknown
	best Decision
	any  bool
}

func (p *Policy) newEval(cwd string) *eval {
	e := &eval{p: p}
	switch {
	case cwd == "":
		e.cwd = p.env.Worktree
	default:
		if abs, ok := p.expand(cwd, p.env.Worktree); ok {
			e.cwd = filepath.Clean(abs)
		}
	}
	return e
}

// hit records one finding; the first finding at the highest level wins.
func (e *eval) hit(l Level, rule, target string) {
	if !e.any || l > e.best.Level {
		e.best = Decision{Level: l, Rule: rule, Target: target}
		e.any = true
	}
}

func (e *eval) result() Decision {
	if !e.any {
		return Decision{Level: Allow, Rule: RuleDefault}
	}
	return e.best
}

// path grades one path access. prog, when set, prefixes the target so audit
// shows which command touched which category ("rm: workspace").
func (e *eval) path(path string, acc access, prog string) {
	e.pathAt(path, e.cwd, acc, prog)
}

func (e *eval) pathAt(path, cwd string, acc access, prog string) {
	c, name := e.p.locate(path, cwd, acc)
	l, rule := grade(c, acc)
	target := name
	if prog != "" {
		target = prog + ": " + name
	}
	e.hit(l, rule, target)
}

// argPath checks a command argument that merely looks like a path. Only the
// categories that deny any access matter here (credentials, AgentRelay data):
// "命令参数落在凭据位置".
func (e *eval) argPath(path, cwd, prog string) {
	c, name := e.p.locate(path, cwd, accRead)
	if c == clsCredential || c == clsSelfData {
		l, rule := grade(c, accRead)
		e.hit(l, rule, prog+": "+name)
	}
}
