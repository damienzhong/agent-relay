package executor

import (
	"path"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

const (
	maxTestDepth   = 4        // nested bash -c levels
	maxTestCommand = 64 << 10 // longer command lines are not parsed
)

// RecognizeTest returns the test result of a command line that ran and
// exited with exitCode, or nil when the line runs no test command. Both
// executors call it for every command that finished and keep the last
// non-nil result as Result.Test.
//
// The last test command of the line counts: go test, npm test, npm run
// test, pnpm test, yarn test, bun test, pytest, python -m pytest, python
// -m unittest, make test, cargo test, jest, vitest and mocha, also behind
// env, timeout, npx, uv run, poetry run and bash -c. exitCode is taken as
// its exit code only when the line ends with it ("cd x && go test"; when
// an earlier command fails the test never ran, which counts as not
// passing). After "go test | tail", "go test; echo", "go test || true" or
// "go test && echo" the exit code belongs to another command, so ExitCode
// is ExitUnknown. Command is the fixed "program subcommand" label, never
// the arguments.
func RecognizeTest(command string, exitCode int) *TestResult {
	var w testWalker
	w.script(command, true, 0)
	if w.label == "" {
		return nil
	}
	if !w.last {
		exitCode = ExitUnknown
	}
	return &TestResult{Command: w.label, ExitCode: exitCode}
}

// testWalker visits the simple commands of a line in order and keeps the
// last test command.
type testWalker struct {
	label string
	last  bool // the line's exit code is the test command's
}

// script parses src. last says whether src's exit code is the line's.
func (w *testWalker) script(src string, last bool, depth int) {
	if depth > maxTestDepth || len(src) > maxTestCommand {
		return
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		f, err = syntax.NewParser(syntax.Variant(syntax.LangZsh)).Parse(strings.NewReader(src), "")
	}
	if err != nil {
		return
	}
	w.stmts(f.Stmts, last, depth)
}

func (w *testWalker) stmts(list []*syntax.Stmt, last bool, depth int) {
	for i, s := range list {
		w.stmt(s, last && i == len(list)-1, depth)
	}
}

func (w *testWalker) stmt(s *syntax.Stmt, last bool, depth int) {
	if s.Negated || s.Background || s.Coprocess {
		last = false
	}
	switch c := s.Cmd.(type) {
	case nil:
	case *syntax.CallExpr:
		w.call(c, last, depth)
	case *syntax.BinaryCmd:
		// a && b, a || b, a | b: the exit code is b's whenever b runs.
		w.stmt(c.X, false, depth)
		w.stmt(c.Y, last, depth)
	case *syntax.Subshell:
		w.stmts(c.Stmts, last, depth)
	case *syntax.Block:
		w.stmts(c.Stmts, last, depth)
	case *syntax.TimeClause:
		if c.Stmt != nil {
			w.stmt(c.Stmt, last, depth)
		}
	default:
		// if, loops, case, functions: visit the nested commands; none of
		// their exit codes is the line's for sure.
		syntax.Walk(c, func(n syntax.Node) bool {
			if s, ok := n.(*syntax.Stmt); ok {
				w.stmt(s, false, depth)
				return false
			}
			return true
		})
	}
}

func (w *testWalker) call(c *syntax.CallExpr, last bool, depth int) {
	var args []string
	for _, word := range c.Args {
		s, ok := literal(word)
		if !ok {
			break // the rest is not known before running
		}
		args = append(args, s)
	}
	args = unwrap(args)
	if len(args) == 0 {
		return
	}
	if src, ok := shellScript(args); ok {
		w.script(src, last, depth+1)
		return
	}
	if label := testLabel(args); label != "" {
		w.label, w.last = label, last
	}
}

// literal returns a word's value when it has no expansions.
func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(unescape(p.Value, false))
		case *syntax.SglQuoted:
			if p.Dollar {
				return "", false
			}
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(unescape(l.Value, true))
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// unescape removes shell backslash escapes; inside double quotes only
// $ ` " \ and newline are escaped.
func unescape(s string, dquoted bool) string {
	if !strings.Contains(s, `\`) {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '\\' && i+1 < len(s) && (!dquoted || strings.IndexByte("$`\"\\\n", s[i+1]) >= 0) {
			i++
			if s[i] != '\n' {
				b.WriteByte(s[i])
			}
			continue
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// unwrap strips programs that run the rest of their arguments as the
// command and keep its exit code.
func unwrap(args []string) []string {
	for len(args) > 0 {
		rest := args[1:]
		switch path.Base(args[0]) {
		case "env":
			rest = skipOptions(rest, "-u", "-P", "-S")
			for len(rest) > 0 && strings.Contains(rest[0], "=") {
				rest = rest[1:]
			}
		case "command", "exec", "nohup", "time":
			rest = skipOptions(rest)
		case "nice":
			rest = skipOptions(rest, "-n")
		case "timeout", "gtimeout":
			rest = skipOptions(rest, "-s", "-k")
			if len(rest) > 0 {
				rest = rest[1:] // the duration
			}
		case "npx", "pnpx", "bunx":
			rest = skipOptions(rest, "-p", "--package")
		case "uv", "poetry", "pipenv", "pdm":
			if len(rest) == 0 || rest[0] != "run" {
				return args
			}
			rest = skipOptions(rest[1:], "--with", "--python", "-p", "--package", "--project", "--directory", "--group", "--extra")
		default:
			return args
		}
		args = rest
	}
	return args
}

// skipOptions drops leading options; the ones in withValue take the next
// argument. "--" ends the options.
func skipOptions(args []string, withValue ...string) []string {
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		opt := args[0]
		args = args[1:]
		if opt == "--" {
			break
		}
		for _, v := range withValue {
			if opt == v && len(args) > 0 {
				args = args[1:]
				break
			}
		}
	}
	return args
}

// shellScript returns the script of "bash -c <script>" and the like.
func shellScript(args []string) (string, bool) {
	switch path.Base(args[0]) {
	case "bash", "sh", "zsh", "dash":
	default:
		return "", false
	}
	c := false
	for i := 1; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-o" || a == "+o" || a == "-O" || a == "+O":
			i++ // option name
		case strings.HasPrefix(a, "--"):
		case strings.HasPrefix(a, "-") && len(a) > 1:
			c = c || strings.Contains(a[1:], "c")
		default:
			return a, c
		}
	}
	return "", false
}

var jsValueOptions = []string{"--prefix", "-C", "--dir", "--filter", "-F", "-w", "--workspace", "--cwd"}

// testLabel returns the label of a test command, "" for anything else.
func testLabel(args []string) string {
	prog, rest := path.Base(args[0]), args[1:]
	switch prog {
	case "go":
		if len(rest) >= 2 && rest[0] == "-C" {
			rest = rest[2:]
		}
		if first(rest) == "test" {
			return "go test"
		}
	case "cargo":
		rest = skipOptions(rest)
		if strings.HasPrefix(first(rest), "+") { // toolchain
			rest = skipOptions(rest[1:])
		}
		if first(rest) == "test" {
			return "cargo test"
		}
	case "npm", "pnpm", "yarn", "bun":
		rest = skipOptions(rest, jsValueOptions...)
		switch sub := first(rest); {
		case sub == "test", sub == "t" && (prog == "npm" || prog == "pnpm"), sub == "tst" && prog == "npm":
			return prog + " test"
		case sub == "run", sub == "run-script" && prog == "npm":
			if script := first(skipOptions(rest[1:], jsValueOptions...)); script == "test" || strings.HasPrefix(script, "test:") {
				return prog + " run test"
			}
		}
	case "pytest", "py.test":
		return "pytest"
	case "jest", "vitest", "mocha":
		return prog
	case "make", "gmake":
		if makeTarget(rest, "test") {
			return "make test"
		}
	default:
		if prog == "python" || prog == "python3" || strings.HasPrefix(prog, "python3.") {
			switch pythonModule(rest) {
			case "pytest":
				return "python -m pytest"
			case "unittest":
				return "python -m unittest"
			}
		}
	}
	return ""
}

func first(args []string) string {
	if len(args) == 0 {
		return ""
	}
	return args[0]
}

// makeTarget reports whether target is among make's goals.
func makeTarget(args []string, target string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-C" || a == "-f" || a == "-I" || a == "-o" || a == "-W" ||
			a == "--directory" || a == "--file" || a == "--include-dir" || a == "--old-file" || a == "--what-if":
			i++
		case (a == "-j" || a == "-l") && i+1 < len(args) && isNumber(args[i+1]):
			i++
		case strings.HasPrefix(a, "-"), strings.Contains(a, "="):
		case a == target:
			return true
		}
	}
	return false
}

func isNumber(s string) bool {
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

// pythonModule returns the module of "python -m <module>", "" when python
// runs a script or inline code instead.
func pythonModule(args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case a == "-m":
			return first(args[i+1:])
		case strings.HasPrefix(a, "-m"):
			return a[2:]
		case a == "-c":
			return ""
		case a == "-X" || a == "-W":
			i++
		case strings.HasPrefix(a, "-"):
		default:
			return ""
		}
	}
	return ""
}
