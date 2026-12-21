package policy

import (
	"regexp"
	"strings"
)

func (e *eval) askUndecidable(prog string, _ []arg, _ cmdCtx) {
	e.hit(Ask, RuleUndecidable, prog)
}

func (e *eval) askOutside(prog string, _ []arg, _ cmdCtx) {
	e.hit(Ask, RuleOutsideWrite, prog)
}

func (e *eval) askDeploy(prog string, rest []arg, _ cmdCtx) {
	e.hit(Ask, RuleDeploy, cmdTarget(prog, rest))
}

func (e *eval) cd(_ string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "")
	cx.st.cwd = e.chdir(cx.st.cwd, p.pos, 0)
}

// shell handles bash/sh/zsh: "-c script" and here-documents are parsed
// recursively; reading a script from a pipe cannot be judged.
func (e *eval) shell(prog string, rest []arg, cx cmdCtx) {
	inline := false
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		if !a.lit {
			break
		}
		if a.s == "--" {
			i++
			break
		}
		if a.s == "-o" || a.s == "+o" || a.s == "-O" || a.s == "+O" || a.s == "--rcfile" || a.s == "--init-file" {
			i++
			continue
		}
		if strings.HasPrefix(a.s, "--") {
			continue
		}
		if (strings.HasPrefix(a.s, "-") || strings.HasPrefix(a.s, "+")) && len(a.s) > 1 {
			if strings.ContainsRune(a.s[1:], 'c') {
				inline = true
			}
			if strings.ContainsRune(a.s[1:], 's') {
				break
			}
			continue
		}
		break
	}
	sub := &shState{cwd: cx.st.cwd} // a child shell: cd does not leak out
	switch {
	case inline:
		if i >= len(rest) || !rest[i].lit {
			e.hit(Ask, RuleUndecidable, prog+" -c")
			return
		}
		e.script(rest[i].s, sub, cx.depth+1)
	case i < len(rest) && rest[i].lit && rest[i].s != "-":
		e.deployScript(rest[i].s)
	case cx.stdin != nil:
		e.script(*cx.stdin, sub, cx.depth+1)
	default:
		e.hit(Ask, RuleUndecidable, prog+" stdin")
	}
}

func (e *eval) evalBuiltin(_ string, rest []arg, cx cmdCtx) {
	var parts []string
	for _, a := range rest {
		if !a.lit {
			e.hit(Ask, RuleUndecidable, "eval")
			return
		}
		parts = append(parts, a.s)
	}
	e.script(strings.Join(parts, " "), cx.st, cx.depth+1)
}

// trap 'cmd' SIGNAL runs cmd later in this shell.
func (e *eval) trap(_ string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "")
	if len(p.pos) < 2 {
		return
	}
	if !p.pos[0].lit {
		e.hit(Ask, RuleUndecidable, "trap")
		return
	}
	e.script(p.pos[0].s, cx.st, cx.depth+1)
}

func (e *eval) source(_ string, rest []arg, _ cmdCtx) {
	if len(rest) > 0 && rest[0].lit {
		e.deployScript(rest[0].s)
	}
}

func (e *eval) su(prog string, rest []arg, cx cmdCtx) {
	e.hit(Ask, RulePrivilege, prog)
	p := parseArgs(rest, "-c --command -s --shell")
	for _, c := range p.val("-c", "--command") {
		if c.lit {
			e.script(c.s, &shState{}, cx.depth+1)
		}
	}
}

// interpreterInfo are options that only print information.
var interpreterInfo = set("-V --version -v -h --help --test -VV")

// python: -c is an inline script, -m pip is pip, a script file is a
// project command, stdin cannot be judged.
func (e *eval) python(prog string, rest []arg, cx cmdCtx) {
	for i := 0; i < len(rest); i++ {
		a := rest[i]
		if !a.lit {
			e.hit(Ask, RuleUndecidable, prog)
			return
		}
		switch {
		case a.s == "-c" || (strings.HasPrefix(a.s, "-") && !strings.HasPrefix(a.s, "--") && strings.HasSuffix(a.s, "c")):
			e.hit(Ask, RuleUndecidable, prog+" -c")
			return
		case a.s == "-m":
			if i+1 >= len(rest) || !rest[i+1].lit {
				e.hit(Ask, RuleUndecidable, prog+" -m")
				return
			}
			if rest[i+1].s == "pip" {
				e.pip(prog+" -m pip", rest[i+2:])
			}
			return
		case a.s == "-W" || a.s == "-X":
			i++
		case interpreterInfo[a.s]:
			return
		case a.s == "-":
			e.hit(Ask, RuleUndecidable, prog+" stdin")
			return
		case strings.HasPrefix(a.s, "-"):
		default:
			e.deployScript(a.s)
			return
		}
	}
	e.hit(Ask, RuleUndecidable, prog+" stdin")
}

func (e *eval) node(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-r --require --import --loader --input-type --env-file")
	if p.has("-e", "--eval", "-p", "--print") || p.short('e') || p.short('p') {
		e.hit(Ask, RuleUndecidable, prog+" -e")
		return
	}
	if s, ok := p.word(0); ok {
		e.deployScript(s)
		return
	}
	for _, o := range p.opts {
		if interpreterInfo[o] {
			return
		}
	}
	e.hit(Ask, RuleUndecidable, prog+" stdin")
}

func (e *eval) deno(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "")
	if s, _ := p.word(0); s == "eval" || s == "repl" {
		e.hit(Ask, RuleUndecidable, "deno "+s)
	}
}

// inlineFlag builds a handler for interpreters whose inline-script flag is
// one of flags (perl -e, ruby -e, php -r, ...). Clusters like -ne count.
func (e *eval) inlineFlag(flags string) handler {
	fs := strings.Fields(flags)
	return func(prog string, rest []arg, cx cmdCtx) {
		for _, a := range rest {
			if !a.lit || !strings.HasPrefix(a.s, "-") || strings.HasPrefix(a.s, "--") {
				continue
			}
			for _, f := range fs {
				if a.s == f || strings.HasSuffix(a.s, f[1:]) && isLetters(a.s[1:]) {
					e.hit(Ask, RuleUndecidable, prog+" "+f)
					return
				}
			}
		}
		p := parseArgs(rest, "-I -M -m -x")
		if s, ok := p.word(0); ok {
			e.deployScript(s)
			return
		}
		e.hit(Ask, RuleUndecidable, prog+" stdin")
	}
}

func isLetters(s string) bool {
	for _, r := range s {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9') {
			return false
		}
	}
	return s != ""
}

var awkUnsafe = regexp.MustCompile(`system\s*\(|getline|\bprintf?\b[^;}]*(>|\|)`)

// awk programs are inline too, but print-only ones are ordinary filters.
func (e *eval) awk(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-F -v -f --file --assign --field-separator")
	if len(p.val("-f", "--file")) > 0 {
		return // program in a file: like any script
	}
	s, ok := p.word(0)
	if !ok || awkUnsafe.MatchString(s) {
		e.hit(Ask, RuleUndecidable, prog)
	}
}

// xargs and find -exec run commands built at run time.
func (e *eval) xargs(prog string, rest []arg, cx cmdCtx) {
	e.hit(Ask, RuleUndecidable, "xargs")
	args := skipOpts(rest, "-n -L -P -s -I -J -E -d -a -R -S --max-args --max-lines --max-procs --replace --delimiter --arg-file")
	if len(args) > 0 {
		e.argv(args, cx)
	}
}

func (e *eval) find(prog string, rest []arg, cx cmdCtx) {
	var roots []arg
	i := 0
	for ; i < len(rest); i++ {
		a := rest[i]
		if a.lit && (strings.HasPrefix(a.s, "-") || a.s == "(" || a.s == "!") {
			if a.s == "-H" || a.s == "-L" || a.s == "-P" || a.s == "-E" || a.s == "-X" || a.s == "-s" || a.s == "-x" || a.s == "-d" {
				continue
			}
			break
		}
		roots = append(roots, a)
	}
	for ; i < len(rest); i++ {
		a := rest[i]
		if !a.lit {
			continue
		}
		switch a.s {
		case "-exec", "-execdir", "-ok", "-okdir":
			e.hit(Ask, RuleUndecidable, "find "+a.s)
			j := i + 1
			for j < len(rest) && !(rest[j].lit && (rest[j].s == ";" || rest[j].s == "+")) {
				j++
			}
			if j > i+1 {
				e.argv(rest[i+1:j], cx)
			}
			i = j
		case "-delete":
			if len(roots) == 0 {
				roots = []arg{{s: ".", lit: true}}
			}
			// Only matches below the roots are removed, not the roots:
			// grade the roots like writes (no parent-of-protected check),
			// but a root that contains the workspace takes it with it (the
			// workspace itself as a root keeps itself).
			// The specific rules first, so they are the one the owner sees.
			for _, r := range roots {
				if r.lit && r.s != "" {
					e.ancestorDelete(r.s, cx.st.cwd, "find -delete", false)
				}
			}
			e.targets("find -delete", roots, accWrite, cx)
		case "-fprint", "-fprint0", "-fprintf", "-fls":
			if i+1 < len(rest) {
				e.targets("find "+a.s, rest[i+1:i+2], accWrite, cx)
			}
		}
	}
}

// targets grades write/delete targets of a command; unknown values Ask.
func (e *eval) targets(prog string, ts []arg, acc access, cx cmdCtx) {
	for _, t := range ts {
		if !t.lit {
			e.hit(Ask, RuleUndecidable, prog)
			continue
		}
		if t.s == "" {
			continue
		}
		e.pathAt(t.s, cx.st.cwd, acc, prog)
	}
}
