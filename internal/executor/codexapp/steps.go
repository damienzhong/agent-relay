package codexapp

import (
	"path"
	"regexp"
	"strconv"
	"strings"

	"mvdan.cc/sh/v3/syntax"
)

// subcommandPrograms are the programs whose first argument names what they
// do ("git push", "go test"); for the others the step shows the program.
var subcommandPrograms = map[string]bool{
	"git": true, "go": true, "npm": true, "pnpm": true, "yarn": true, "bun": true, "cargo": true,
	"make": true, "docker": true, "kubectl": true, "helm": true, "gh": true, "glab": true,
	"pip": true, "pip3": true, "brew": true, "uv": true, "poetry": true, "swift": true, "terraform": true,
}

var (
	safeProgram = regexp.MustCompile(`^[A-Za-z0-9._+-]{1,32}$`)
	safeSub     = regexp.MustCompile(`^[a-z][a-z0-9-]{0,31}$`)
)

// stepText is the progress step of a command: "在跑 <program subcommand>",
// for example "在跑 go test". It never shows arguments, paths or the rest
// of the command line. Codex runs commands as /bin/zsh -c '<command>' and
// lists the command itself in commandActions, which is used when present.
func stepText(command string, actions []commandAction) string {
	src := command
	if len(actions) > 0 && strings.TrimSpace(actions[0].Command) != "" {
		src = actions[0].Command
	}
	prog, sub := firstProgram(src, 0)
	switch {
	case prog == "":
		return "在跑命令"
	case sub != "":
		return "在跑 " + prog + " " + sub
	default:
		return "在跑 " + prog
	}
}

// fileStep is the progress step of a file change.
func fileStep(n int) string { return "改了 " + strconv.Itoa(n) + " 个文件" }

// firstProgram returns the program and subcommand of the first command in
// src that does something (cd, export and the like are skipped).
func firstProgram(src string, depth int) (prog, sub string) {
	if depth > 3 || len(src) > 64<<10 {
		return "", ""
	}
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		return "", ""
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		if prog != "" {
			return false
		}
		call, ok := n.(*syntax.CallExpr)
		if !ok {
			return true
		}
		var args []string
		for _, w := range call.Args {
			s, ok := literal(w)
			if !ok {
				break
			}
			args = append(args, s)
		}
		args = stripWrappers(args)
		if len(args) == 0 {
			return false
		}
		base := path.Base(args[0])
		switch base {
		case "cd", "pushd", "popd", "export", "set", "unset", "source", ".", "true", ":":
			return false
		case "bash", "sh", "zsh", "dash":
			for i := 1; i < len(args)-1; i++ {
				if strings.HasPrefix(args[i], "-") && !strings.HasPrefix(args[i], "--") && strings.Contains(args[i], "c") {
					prog, sub = firstProgram(args[i+1], depth+1)
					return false
				}
			}
		}
		if !safeProgram.MatchString(base) {
			prog = "命令"
			return false
		}
		prog = base
		if subcommandPrograms[base] {
			sub = firstWord(base, args[1:])
		}
		return false
	})
	return prog, sub
}

// literal returns a word's value when it has no expansions.
func literal(w *syntax.Word) (string, bool) {
	var b strings.Builder
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit:
			b.WriteString(p.Value)
		case *syntax.SglQuoted:
			b.WriteString(p.Value)
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				l, ok := q.(*syntax.Lit)
				if !ok {
					return "", false
				}
				b.WriteString(l.Value)
			}
		default:
			return "", false
		}
	}
	return b.String(), true
}

// stripWrappers drops env assignments and programs that run the rest of
// their arguments.
func stripWrappers(args []string) []string {
	for len(args) > 0 {
		switch path.Base(args[0]) {
		case "env":
			args = args[1:]
			for len(args) > 0 && (strings.Contains(args[0], "=") || strings.HasPrefix(args[0], "-")) {
				args = args[1:]
			}
		case "command", "exec", "nohup", "time", "nice":
			args = args[1:]
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				args = args[1:]
			}
		case "timeout", "gtimeout":
			args = args[1:]
			for len(args) > 0 && strings.HasPrefix(args[0], "-") {
				args = args[1:]
			}
			if len(args) > 0 {
				args = args[1:]
			}
		default:
			return args
		}
	}
	return args
}

// firstWord returns the subcommand: the first argument that is not an
// option, skipping the values of git -C/-c and go -C.
func firstWord(prog string, args []string) string {
	for i := 0; i < len(args); i++ {
		a := args[i]
		if (prog == "git" && (a == "-C" || a == "-c")) || (prog == "go" && a == "-C") || (prog == "make" && (a == "-C" || a == "-f")) {
			i++
			continue
		}
		if strings.HasPrefix(a, "-") {
			continue
		}
		if safeSub.MatchString(a) {
			return a
		}
		return ""
	}
	return ""
}

// CommandStep is the progress step of a shell command line, as stepText
// makes it: other executors (Claude Code) use it for their command tool.
func CommandStep(command string) string { return stepText(command, nil) }
