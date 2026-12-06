package policy

import (
	"path/filepath"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	maxDepth      = 4        // nested bash -c / eval levels
	maxCommandLen = 64 << 10 // longer command lines are not parsed
)

// shState is the shell state that matters for grading: the working
// directory ("" once it cannot be known statically).
type shState struct {
	cwd string
}

// arg is one shell word. lit is false when the word contains expansions
// whose value is unknown before running (variables, substitutions, ...).
type arg struct {
	s   string
	lit bool
}

// cmdCtx carries what a simple command sees besides its words.
type cmdCtx struct {
	st    *shState
	depth int
	stdin *string           // literal here-document or here-string, if any
	env   map[string]string // literal assignments in front of the command

	wrappers []string // wrapper programs stripped in front (sudo, env, ...)
}

func (e *eval) command(cmd string) {
	if strings.TrimSpace(cmd) == "" {
		e.hit(Ask, RuleUndecidable, "empty-command")
		return
	}
	st := &shState{cwd: e.cwd}
	e.script(cmd, st, 0)
}

// script parses and grades a shell script at the given nesting depth.
func (e *eval) script(src string, st *shState, depth int) {
	if depth > maxDepth {
		e.hit(Ask, RuleUndecidable, "nesting-too-deep")
		return
	}
	if len(src) > maxCommandLen {
		e.hit(Ask, RuleUndecidable, "command-too-long")
		return
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		f, err = syntax.NewParser(syntax.Variant(syntax.LangZsh)).Parse(strings.NewReader(src), "")
	}
	if err != nil {
		e.hit(Ask, RuleUndecidable, "unparsed")
		return
	}
	e.stmts(f.Stmts, st, depth)
}

func (e *eval) stmts(list []*syntax.Stmt, st *shState, depth int) {
	for _, s := range list {
		e.stmt(s, st, depth)
	}
}

func (e *eval) stmt(s *syntax.Stmt, st *shState, depth int) {
	var stdin *string
	for _, r := range s.Redirs {
		e.redirect(r, st, depth, &stdin)
	}
	switch c := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		e.call(c, st, depth, stdin)
	case *syntax.BinaryCmd:
		if c.Op == syntax.Pipe || c.Op == syntax.PipeAll {
			// Each side of a pipe runs in its own subshell.
			x, y := *st, *st
			e.stmt(c.X, &x, depth)
			e.stmt(c.Y, &y, depth)
			return
		}
		e.stmt(c.X, st, depth)
		e.stmt(c.Y, st, depth)
	case *syntax.Subshell:
		sub := *st
		e.stmts(c.Stmts, &sub, depth)
	case *syntax.Block:
		e.stmts(c.Stmts, st, depth)
	case *syntax.TimeClause:
		if c.Stmt != nil {
			e.stmt(c.Stmt, st, depth)
		}
	default:
		// if/while/for/case/functions/[[ ]]/declare...: grade every nested
		// statement and substitution. A cd inside makes the cwd unknown.
		sub := *st
		syntax.Walk(c, func(n syntax.Node) bool {
			switch n := n.(type) {
			case *syntax.Stmt:
				e.stmt(n, &sub, depth)
				return false
			case *syntax.CmdSubst:
				cs := *st
				e.stmts(n.Stmts, &cs, depth)
				return false
			case *syntax.ProcSubst:
				ps := *st
				e.stmts(n.Stmts, &ps, depth)
				return false
			}
			return true
		})
		if sub.cwd != st.cwd {
			st.cwd = ""
		}
	}
}

// substs grades command and process substitutions inside a word.
func (e *eval) substs(n syntax.Node, st *shState, depth int) {
	if n == nil {
		return
	}
	syntax.Walk(n, func(n syntax.Node) bool {
		switch n := n.(type) {
		case *syntax.CmdSubst:
			cs := *st
			e.stmts(n.Stmts, &cs, depth)
			return false
		case *syntax.ProcSubst:
			ps := *st
			e.stmts(n.Stmts, &ps, depth)
			return false
		}
		return true
	})
}

func (e *eval) redirect(r *syntax.Redirect, st *shState, depth int, stdin **string) {
	if r.Word != nil {
		e.substs(r.Word, st, depth)
	}
	if r.Hdoc != nil {
		e.substs(r.Hdoc, st, depth)
		if a := wordArg(r.Hdoc); a.lit {
			*stdin = &a.s
		}
	}
	if r.Word == nil {
		return
	}
	w := wordArg(r.Word)
	switch r.Op {
	case syntax.RdrOut, syntax.AppOut, syntax.RdrClob, syntax.AppClob, syntax.RdrAll,
		syntax.RdrAllClob, syntax.AppAll, syntax.AppAllClob, syntax.RdrInOut:
		e.redirTarget(w, st, accWrite)
	case syntax.DplOut, syntax.DplIn:
		if w.lit && (w.s == "-" || isDigits(w.s)) {
			return // fd duplication, not a file
		}
		e.redirTarget(w, st, accWrite)
	case syntax.RdrIn:
		e.redirTarget(w, st, accRead)
	case syntax.WordHdoc:
		if w.lit {
			*stdin = &w.s
		}
	}
}

func (e *eval) redirTarget(w arg, st *shState, acc access) {
	if !w.lit {
		e.hit(Ask, RuleUndecidable, "redirect")
		return
	}
	e.pathAt(w.s, st.cwd, acc, "redirect")
}

func (e *eval) call(c *syntax.CallExpr, st *shState, depth int, stdin *string) {
	env := map[string]string{}
	for _, a := range c.Assigns {
		e.substs(a.Value, st, depth)
		if a.Array != nil {
			e.substs(a.Array, st, depth)
		}
		if a.Name != nil && a.Value != nil {
			if v := wordArg(a.Value); v.lit {
				env[a.Name.Value] = v.s
			} else {
				env[a.Name.Value] = "\x00" // unknown value
			}
		}
	}
	for _, w := range c.Args {
		e.substs(w, st, depth)
	}
	if len(c.Args) == 0 {
		return
	}
	args := make([]arg, len(c.Args))
	for i, w := range c.Args {
		args[i] = wordArg(w)
	}
	e.argv(args, cmdCtx{st: st, depth: depth, stdin: stdin, env: env})
}

// wordArg flattens a word to its literal value when it has one.
func wordArg(w *syntax.Word) arg {
	if w == nil {
		return arg{}
	}
	var b strings.Builder
	lit := true
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(p.Value, false))
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				if l, ok := q.(*syntax.Lit); ok {
					b.WriteString(unescape(l.Value, true))
				} else {
					lit = false
				}
			}
		default:
			lit = false
		}
	}
	return arg{s: b.String(), lit: lit}
}

// unescape removes shell backslash escapes from a literal.
func unescape(s string, dquoted bool) string {
	if !strings.Contains(s, "\\") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) {
			n := s[i+1]
			if !dquoted || strings.IndexByte("$`\"\\\n", n) >= 0 {
				i++
				if n != '\n' {
					b.WriteByte(n)
				}
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// argv grades one simple command: strips wrappers, checks every argument
// that looks like a path, then applies the program's rules.
func (e *eval) argv(args []arg, cx cmdCtx) {
	e.frames = append(e.frames, Allow)
	var progs, positional []string
	target := ""
	defer func() {
		def := e.frames[len(e.frames)-1]
		e.frames = e.frames[:len(e.frames)-1]
		if len(e.p.local) > 0 && len(progs) > 0 {
			e.localProgram(progs, positional, def, target)
		}
	}()
	args = e.stripWrappers(args, &cx)
	progs = cx.wrappers
	if len(args) == 0 {
		return
	}
	if !args[0].lit {
		e.hit(Ask, RuleUndecidable, "dynamic-program")
		e.argPaths("?", args[1:], cx)
		return
	}
	prog := filepath.Base(args[0].s)
	rest := args[1:]
	target = cmdTarget(prog, rest)
	progs = append(progs, prog)
	positional = positionalWords(prog, rest)
	e.hit(Allow, RuleDefault, target)
	e.argPaths(prog, rest, cx)
	e.bypassArgs(prog, rest)
	e.program(args[0].s, prog, rest, cx)
}

// argPaths applies the credential / AgentRelay-data check to arguments that
// look like paths, including "--opt=value" values and curl-style "@file".
func (e *eval) argPaths(prog string, args []arg, cx cmdCtx) {
	for _, a := range args {
		if !a.lit {
			continue
		}
		for _, s := range []string{a.s, afterEq(a.s), strings.TrimPrefix(a.s, "@")} {
			if looksLikePath(s) {
				e.argPath(s, cx.st.cwd, prog)
			}
		}
	}
}

// afterEq returns the value of "--opt=value" or "NAME=value" (dd if=...).
func afterEq(s string) string {
	k, v, ok := strings.Cut(s, "=")
	if !ok || strings.Contains(k, "/") {
		return ""
	}
	return v
}

func looksLikePath(s string) bool {
	if s == "" || strings.Contains(s, "://") || strings.ContainsAny(s, "\n") {
		return false
	}
	return s[0] == '/' || s[0] == '~' || s[0] == '.' || strings.Contains(s, "/")
}

// stripWrappers removes env, sudo, command, nohup, time and similar
// prefixes, grading the wrapper itself where it matters.
func (e *eval) stripWrappers(args []arg, cx *cmdCtx) []arg {
	for len(args) > 0 && args[0].lit {
		name := filepath.Base(args[0].s)
		rest := args[1:]
		switch name {
		case "env":
			i := 0
		envOpts:
			for i < len(rest) {
				a := rest[i]
				switch {
				case !a.lit:
					break envOpts
				case a.s == "--":
					i++
					break envOpts
				case a.s == "-u" || a.s == "-P" || a.s == "--unset" || a.s == "-C" || a.s == "--chdir":
					if a.s == "-C" || a.s == "--chdir" {
						cx.st = &shState{cwd: e.chdir(cx.st.cwd, rest, i+1)}
					}
					i += 2
				case a.s == "-S" || a.s == "--split-string" || strings.HasPrefix(a.s, "--split-string="):
					// The string is split into a new command line.
					if s := splitString(rest, i); s != nil && s.lit {
						e.script(s.s, cx.st, cx.depth+1)
					} else {
						e.hit(Ask, RuleUndecidable, "env -S")
					}
					return nil
				case strings.HasPrefix(a.s, "-"):
					i++
				case strings.Contains(a.s, "=") && !strings.HasPrefix(a.s, "="):
					k, v, _ := strings.Cut(a.s, "=")
					cx.env[k] = v
					i++
				default:
					break envOpts
				}
			}
			args = rest[i:]
		case "sudo", "doas":
			e.hit(Ask, RulePrivilege, name)
			args = skipOpts(rest, "-u -g -h -p -C -D -r -t -U -T --user --group --host --prompt --chdir --role --type --other-user --close-from --command-timeout")
			if len(rest) > 0 && hasLit(rest, "-e", "--edit") {
				e.hit(Ask, RuleUndecidable, name+" -e")
				return nil
			}
		case "command":
			if hasLit(rest, "-v", "-V") {
				return nil // lookup only
			}
			args = skipOpts(rest, "")
		case "builtin", "nohup":
			args = rest
		case "exec":
			args = skipOpts(rest, "-a")
		case "time":
			args = skipOpts(rest, "-o -f --output --format")
		case "nice":
			args = skipOpts(rest, "-n --adjustment")
		case "timeout", "gtimeout":
			args = skipOpts(rest, "-s -k --signal --kill-after")
			if len(args) > 0 {
				args = args[1:] // duration
			}
		case "caffeinate":
			args = skipOpts(rest, "-t -w")
		case "stdbuf":
			args = skipOpts(rest, "-i -o -e --input --output --error")
		case "watch":
			args = skipOpts(rest, "-n -d --interval --differences")
		default:
			return args
		}
		cx.wrappers = append(cx.wrappers, name)
	}
	return args
}

// positionalWords are the leading literal positional arguments, used to
// match local rules ("git push" -> [push ...] after global options).
func positionalWords(prog string, rest []arg) []string {
	var out []string
	if prog == "git" {
		_, sub, r := gitSplit(rest)
		if sub == "" {
			return nil
		}
		out, rest = []string{sub}, r
	}
	for _, a := range parseArgs(rest, "").pos {
		if !a.lit {
			break
		}
		out = append(out, a.s)
	}
	return out
}

func splitString(rest []arg, i int) *arg {
	a := rest[i]
	if strings.HasPrefix(a.s, "--split-string=") {
		return &arg{s: strings.TrimPrefix(a.s, "--split-string="), lit: a.lit}
	}
	if i+1 < len(rest) {
		v := rest[i+1]
		// The remaining words are appended to the split string.
		for _, r := range rest[i+2:] {
			v.s += " " + r.s
			v.lit = v.lit && r.lit
		}
		return &v
	}
	return nil
}

// skipOpts drops leading options; names listed in valued take a value.
func skipOpts(args []arg, valued string) []arg {
	vals := strings.Fields(valued)
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !a.lit || !strings.HasPrefix(a.s, "-") || a.s == "-" {
			return args[i:]
		}
		if a.s == "--" {
			return args[i+1:]
		}
		if !strings.Contains(a.s, "=") && contains(vals, a.s) {
			i++
		}
	}
	return nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

func hasLit(args []arg, names ...string) bool {
	for _, a := range args {
		if a.lit && contains(names, a.s) {
			return true
		}
	}
	return false
}

// chdir returns the directory after "cd args[i]"; "" when unknown.
func (e *eval) chdir(cwd string, args []arg, i int) string {
	if i >= len(args) {
		return e.p.env.Home
	}
	a := args[i]
	if !a.lit || a.s == "-" {
		return ""
	}
	abs, ok := e.p.expand(a.s, cwd)
	if !ok {
		return ""
	}
	return filepath.Clean(realPath(abs))
}

// subcommandTools report "program subcommand" as their target.
var subcommandTools = map[string]int{
	"git": 1, "go": 1, "npm": 1, "pnpm": 1, "yarn": 1, "bun": 1, "cargo": 1, "pip": 1, "pip3": 1,
	"uv": 1, "poetry": 1, "brew": 1, "docker": 1, "kubectl": 1, "oc": 1, "helm": 1, "make": 1,
	"security": 1, "terraform": 1, "tofu": 1, "pulumi": 1, "launchctl": 1, "defaults": 1,
	"gem": 1, "bundle": 1, "composer": 1, "deno": 1, "swift": 1, "xcrun": 1, "fly": 1, "flyctl": 1,
	"vercel": 1, "netlify": 1, "firebase": 1, "wrangler": 1, "cdk": 1, "sam": 1, "serverless": 1,
	"sls": 1, "eas": 1, "goreleaser": 1, "twine": 1, "pod": 1, "apt": 1, "apt-get": 1,
	"gh": 2, "glab": 2, "argocd": 2, "aws": 2, "gcloud": 2, "az": 2,
}

// cmdTarget is the redacted description of a simple command: the program
// name and, for well-known tools, its subcommand words. Never arguments.
func cmdTarget(prog string, rest []arg) string {
	n := subcommandTools[prog]
	out := prog
	if prog == "git" {
		_, sub, _ := gitSplit(rest)
		if sub != "" {
			return "git " + sub
		}
		return out
	}
	for _, a := range rest {
		if n == 0 {
			break
		}
		if !a.lit || strings.HasPrefix(a.s, "-") {
			continue
		}
		if !isWord(a.s) {
			break
		}
		out += " " + a.s
		n--
	}
	return out
}

func isWord(s string) bool {
	if s == "" || len(s) > 32 {
		return false
	}
	for i, r := range s {
		ok := (r >= 'a' && r <= 'z') || (i > 0 && ((r >= '0' && r <= '9') || r == '-' || r == '_' || r == ':'))
		if !ok {
			return false
		}
	}
	return true
}
