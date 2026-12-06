package policy

import "path/filepath"

// eval accumulates the strictest hit while one action is graded.
type eval struct {
	p    *Policy
	cwd  string // starting directory; "" when unknown
	best Decision
	any  bool

	// frames hold the default level of each simple command being graded
	// (innermost last), so a local rule can be compared with it.
	frames   []Level
	loosened []violation
}

// violation is a local rule whose level is below the default level of the
// unit (simple command or path access) it matched.
type violation struct {
	rule       string
	def, local Level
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

// hit records one default-rule finding; the first finding at the highest
// level wins.
func (e *eval) hit(l Level, rule, target string) {
	for i := range e.frames {
		e.frames[i] = max(e.frames[i], l)
	}
	e.record(l, rule, target)
}

func (e *eval) record(l Level, rule, target string) {
	if !e.any || l > e.best.Level {
		e.best = Decision{Level: l, Rule: rule, Target: target}
		e.any = true
	}
}

// localHit applies a matching local rule to a unit whose default level is
// def. The stricter level wins; a lower one is remembered as loosening.
func (e *eval) localHit(r localRule, def Level, target string) {
	if r.Level < def {
		e.loosened = append(e.loosened, violation{rule: r.ID, def: def, local: r.Level})
	}
	e.record(r.Level, r.ID, target)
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
	e.localPath(path, cwd, acc, l, target)
}

func (e *eval) localPath(path, cwd string, acc access, def Level, target string) {
	if len(e.p.local) == 0 {
		return
	}
	abs, ok := e.p.expand(path, cwd)
	if !ok {
		return
	}
	forms := []string{filepath.Clean(abs), realPath(abs)}
	for _, r := range e.p.local {
		if r.matchPath(forms, acc) {
			e.localHit(r, def, target)
		}
	}
}

// localProgram applies program rules to one simple command; progs are the
// wrappers (sudo, env, ...) and the real program, def its default level.
func (e *eval) localProgram(progs []string, positional []string, def Level, target string) {
	for _, r := range e.p.local {
		for i, prog := range progs {
			pos := positional
			if i < len(progs)-1 {
				pos = nil // wrappers only match rules without args
			}
			if r.matchProgram(prog, pos) {
				e.localHit(r, def, target)
				break
			}
		}
	}
}

// argPath checks a command argument that merely looks like a path. Only the
// categories that deny any access matter here (credentials, AgentRelay data):
// "命令参数落在凭据位置".
func (e *eval) argPath(path, cwd, prog string) {
	c, name := e.p.locate(path, cwd, accRead)
	def := Allow
	if c == clsCredential || c == clsSelfData {
		l, rule := grade(c, accRead)
		e.hit(l, rule, prog+": "+name)
		def = l
	}
	e.localPath(path, cwd, accRead, def, prog+": "+name)
}
