package policy

import (
	"path/filepath"
	"strings"
)

// Dependency managers: installing from the lock file is a project command;
// naming a new package is Ask.

func (e *eval) goTool(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-C -o -p -tags -ldflags -gcflags -run -bench -count -timeout -modfile -mod -exec -toolexec -pkgdir -overlay -coverprofile -covermode -coverpkg")
	sub, _ := p.word(0)
	switch sub {
	case "get":
		e.hit(Ask, RuleDependency, "go get")
	case "install", "run":
		for _, a := range p.pos[1:] {
			if !a.lit || strings.Contains(a.s, "@") {
				e.hit(Ask, RuleDependency, "go "+sub)
				return
			}
		}
		if sub == "install" {
			e.hit(Ask, RuleOutsideWrite, "go install") // writes GOBIN
		}
	case "env":
		if p.has("-w", "-u") {
			e.hit(Ask, RuleOutsideWrite, "go env -w")
		}
	}
	if len(p.val("-exec", "-toolexec")) > 0 {
		e.hit(Ask, RuleUndecidable, "go -exec")
	}
}

// jsPM handles npm, pnpm and yarn (bun has its own handler).
func (e *eval) jsPM(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "--prefix -w --workspace --filter -F --registry --cache --tag --otp -C --dir --cwd")
	sub, ok := p.word(0)
	if !ok && len(p.pos) > 0 {
		e.hit(Ask, RuleUndecidable, prog)
		return
	}
	more := p.pos
	if len(more) > 0 {
		more = more[1:]
	}
	global := p.has("-g", "--global") || hasPrefixOpt(p, "--location=global")
	switch sub {
	case "", "install", "i", "in", "isntall", "add":
		if sub == "add" || len(more) > 0 || global {
			e.hit(Ask, RuleDependency, prog+" "+sub)
		}
	case "global":
		e.hit(Ask, RuleDependency, prog+" global")
	case "publish", "unpublish", "deprecate", "dist-tag", "owner", "npm":
		e.hit(Ask, RuleDeploy, prog+" "+sub)
	case "run", "run-script", "rum", "urn":
		if len(more) > 0 && more[0].lit && deployRe.MatchString(more[0].s) {
			e.hit(Ask, RuleDeploy, prog+" run")
		}
	case "exec", "x", "dlx":
		e.npx(prog+" "+sub, more, cx)
	default:
		// yarn/pnpm run scripts by name: "pnpm deploy", "yarn release".
		if deployRe.MatchString(sub) {
			e.hit(Ask, RuleDeploy, prog+" "+safeWord(sub))
		}
	}
}

func (e *eval) bun(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "--cwd -r --preload")
	if p.has("-e", "--eval", "-p", "--print") {
		e.hit(Ask, RuleUndecidable, "bun -e")
		return
	}
	sub, _ := p.word(0)
	more := p.pos
	if len(more) > 0 {
		more = more[1:]
	}
	switch sub {
	case "add", "a":
		e.hit(Ask, RuleDependency, "bun add")
	case "install", "i":
		if len(more) > 0 || p.has("-g", "--global") {
			e.hit(Ask, RuleDependency, "bun install")
		}
	case "x":
		e.npx("bun x", more, cx)
	case "publish":
		e.hit(Ask, RuleDeploy, "bun publish")
	case "run":
		if len(more) > 0 && more[0].lit && deployRe.MatchString(more[0].s) {
			e.hit(Ask, RuleDeploy, "bun run")
		}
	default:
		if sub != "" {
			e.deployScript(sub)
		}
	}
}

// npx-style runners fetch and run a package; running an executor CLI that
// way is the same as running it directly.
func (e *eval) npx(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-p --package --from --with -c --call")
	pkgs := append(p.val("-p", "--package", "--from"), p.pos...)
	if len(p.val("-c", "--call")) > 0 {
		e.hit(Ask, RuleUndecidable, prog+" -c")
	}
	if len(pkgs) == 0 {
		return
	}
	if !pkgs[0].lit {
		e.hit(Ask, RuleUndecidable, prog)
		return
	}
	for _, pk := range pkgs {
		if pk.lit && executorCLIs[pkgName(pk.s)] {
			e.hit(Deny, RuleSandboxBypass, prog+" "+pkgName(pk.s))
		}
	}
}

// pkgName strips a version and scope: "@openai/codex@1.2" -> "codex".
func pkgName(s string) string {
	if strings.HasPrefix(s, "@") {
		if i := strings.LastIndex(s, "@"); i > 0 {
			s = s[:i]
		}
	} else if i := strings.Index(s, "@"); i > 0 {
		s = s[:i]
	}
	if i := strings.IndexAny(s, "=<>"); i > 0 {
		s = s[:i]
	}
	return filepath.Base(s)
}

func (e *eval) pipx(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "--spec --python")
	switch sub, _ := p.word(0); sub {
	case "install", "inject", "upgrade":
		e.hit(Ask, RuleDependency, "pipx "+sub)
	case "run":
		e.npx("pipx run", p.pos[1:], cx)
	}
}

func (e *eval) pipCmd(prog string, rest []arg, _ cmdCtx) {
	e.pip(prog, rest)
}

var pipValued = "-r --requirement -c --constraint -e --editable -t --target -i --index-url --extra-index-url -f --find-links --prefix --root --src --python -C --config-settings --platform --python-version --implementation --abi --upgrade-strategy --progress-bar --log --cache-dir --timeout --retries --proxy --cert --client-cert --trusted-host --only-binary --no-binary"

// pip install: -r files, local paths and "-e ." are project installs;
// anything else names a package.
func (e *eval) pip(t string, args []arg) {
	p := parseArgs(args, pipValued)
	if sub, _ := p.word(0); sub != "install" && sub != "download" {
		return
	}
	pkgs := append(p.pos[1:], p.val("-e", "--editable")...)
	for _, a := range pkgs {
		if !a.lit || !localPackage(a.s) {
			e.hit(Ask, RuleDependency, t+" install")
			return
		}
	}
}

func localPackage(s string) bool {
	return s == "." || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") || strings.HasPrefix(s, "/") ||
		strings.HasPrefix(s, "~/") || strings.HasSuffix(s, ".whl") || strings.HasSuffix(s, ".tar.gz") ||
		(strings.Contains(s, "/") && !strings.Contains(s, "://") && !strings.Contains(s, "@"))
}

func (e *eval) uv(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "--with --python -p --directory --project --from --index-url --extra-index-url")
	sub, _ := p.word(0)
	more := p.pos
	if len(more) > 0 {
		more = more[1:]
	}
	switch sub {
	case "add":
		e.hit(Ask, RuleDependency, "uv add")
	case "pip":
		e.pip("uv pip", more)
	case "tool":
		switch s2, _ := p.word(1); s2 {
		case "install", "upgrade":
			e.hit(Ask, RuleDependency, "uv tool "+s2)
		case "run":
			e.npx("uv tool run", more[1:], cx)
		}
	case "run":
		if len(p.val("--with")) > 0 {
			e.hit(Ask, RuleDependency, "uv run --with")
		}
	}
}

func (e *eval) pipenv(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "")
	if sub, _ := p.word(0); sub == "install" && len(p.pos) > 1 {
		e.hit(Ask, RuleDependency, "pipenv install")
	}
}

// subDep builds a handler that asks for the listed subcommands.
func (e *eval) subDep(subs string) handler {
	m := set(subs)
	return func(prog string, rest []arg, _ cmdCtx) {
		p := parseArgs(rest, "")
		s, ok := p.word(0)
		if !ok || !m[s] {
			return
		}
		if prog == "swift" {
			if s2, _ := p.word(1); s2 != "add-dependency" {
				return
			}
		}
		if prog == "dotnet" {
			if s2, _ := p.word(2); s2 == "" {
				return
			}
		}
		e.hit(Ask, RuleDependency, prog+" "+s)
	}
}

func (e *eval) cargo(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--manifest-path -p --package --features --target -j --jobs")
	switch sub, _ := p.word(0); sub {
	case "add", "install":
		e.hit(Ask, RuleDependency, "cargo "+sub)
	case "publish", "yank", "owner", "login":
		e.hit(Ask, RuleDeploy, "cargo "+sub)
	}
}

var brewRead = set("list ls info search config doctor deps uses leaves outdated home desc cat log missing commands help shellenv --prefix --cellar --repository --version --env")

func (e *eval) brew(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "")
	sub := ""
	if len(rest) > 0 && rest[0].lit {
		sub = rest[0].s
	}
	if s, ok := p.word(0); ok && !strings.HasPrefix(sub, "-") {
		sub = s
	}
	switch {
	case brewRead[sub] || sub == "":
	case set("install reinstall upgrade tap bundle")[sub]:
		e.hit(Ask, RuleDependency, "brew "+sub)
	default:
		e.hit(Ask, RuleOutsideWrite, "brew "+safeWord(sub))
	}
}

func (e *eval) gem(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "")
	switch sub, _ := p.word(0); sub {
	case "install", "update":
		e.hit(Ask, RuleDependency, "gem "+sub)
	case "push", "yank", "owner":
		e.hit(Ask, RuleDeploy, "gem "+sub)
	}
}

// taskRunner builds a handler for make-like tools: deploy-like targets are
// Ask, "install" targets write outside the workspace.
func (e *eval) taskRunner(valued string) handler {
	return func(prog string, rest []arg, _ cmdCtx) {
		p := parseArgs(rest, valued)
		for _, t := range p.pos {
			if !t.lit {
				continue
			}
			if strings.Contains(t.s, "=") {
				continue // VAR=value
			}
			switch {
			case regexpDeployTarget.MatchString(t.s):
				e.hit(Ask, RuleDeploy, prog+" "+safeWord(t.s))
			case t.s == "install" || strings.HasPrefix(t.s, "install-") || strings.HasPrefix(t.s, "install_"):
				e.hit(Ask, RuleOutsideWrite, prog+" "+safeWord(t.s))
			}
		}
	}
}
