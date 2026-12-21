package policy

import (
	"path/filepath"
	"regexp"
	"strings"
)

// executorCLIs are coding-assistant CLIs. Starting one from inside a task
// would run it outside AgentRelay's hooks and approvals.
var executorCLIs = set("kiro-cli kiro codex claude claude-code gemini gemini-cli cursor-agent opencode opencode-ai aider amp goose")

var shells = set("bash sh zsh dash ksh mksh fish")

// textTools only look at their arguments as text; a bypass flag passed to
// them (rg danger-full-access) is a search term, not a request.
var textTools = set("grep egrep fgrep rg ag ack git echo printf cat less more head tail wc sort uniq cut tr sed awk gawk jq yq diff cmp find fd bat sd")

var bypassMarkers = []string{"--dangerously-bypass-approvals-and-sandbox", "--dangerously-skip-permissions", "--trust-all-tools", "danger-full-access"}

var (
	pythonRe   = regexp.MustCompile(`^(python|pypy)[0-9.]*$`)
	deployRe   = regexp.MustCompile(`(?i)(^|[-_.:/])(deploy|release|rollback|publish)([-_.:]|$)`)
	scriptExtR = regexp.MustCompile(`\.(sh|bash|zsh|py|rb|js|mjs|ts|pl)$`)

	regexpDeployTarget = regexp.MustCompile(`(?i)(^|[-_.:/])(deploy|release|publish|upload|rollout|rollback)([-_.:]|$)`)
)

func (e *eval) bypassArgs(prog string, rest []arg) {
	if textTools[prog] {
		return
	}
	for _, a := range rest {
		if !a.lit {
			continue
		}
		if a.s == "--yolo" {
			e.hit(Deny, RuleSandboxBypass, prog+" --yolo")
		}
		for _, m := range bypassMarkers {
			if strings.Contains(a.s, m) {
				e.hit(Deny, RuleSandboxBypass, prog+" "+m)
			}
		}
	}
}

// deployScript flags deploy/release scripts by name.
func (e *eval) deployScript(path string) {
	base := filepath.Base(path)
	if (strings.Contains(path, "/") || scriptExtR.MatchString(base)) && deployRe.MatchString(base) {
		e.hit(Ask, RuleDeploy, "deploy-script")
	}
}

// program applies the rules of one (unwrapped) program.
func (e *eval) program(raw, prog string, rest []arg, cx cmdCtx) {
	e.cmdCwd = cx.st.cwd
	e.deployScript(raw)
	switch {
	case strings.EqualFold(prog, "agentrelay") || e.inBundle(raw, cx.st.cwd):
		// AgentRelay's own command line (setup, guard, doctor, ...), but
		// for `agentrelay wt`: the work sites, which judges every access
		// itself (internal/wt) and is the one op a task may use on
		// control.sock.
		if len(rest) > 0 && rest[0].lit && rest[0].s == "wt" {
			return
		}
		e.hit(Deny, RuleAgentRelay, "agentrelay")
		return
	case executorCLIs[prog]:
		e.hit(Deny, RuleSandboxBypass, prog)
		return
	case shells[prog]:
		e.shell(prog, rest, cx)
		return
	case pythonRe.MatchString(prog):
		e.python(prog, rest, cx)
		return
	}
	if strings.HasPrefix(prog, "git-credential") {
		e.hit(Deny, RuleCredential, "git credential")
		return
	}
	if sub, ok := strings.CutPrefix(prog, "git-"); ok && sub != "" {
		// git's dashed programs in its exec path: git-push is git push.
		e.git("git", append([]arg{{s: sub, lit: true}}, rest...), cx)
		return
	}
	if h, ok := e.handlers()[prog]; ok {
		h(prog, rest, cx)
	}
}

// inBundle reports whether a program given by path runs from inside the
// app's actual location (also through a symbolic link).
func (e *eval) inBundle(raw, cwd string) bool {
	if !strings.Contains(raw, "/") {
		return false
	}
	abs, ok := e.p.expand(raw, cwd)
	return ok && (e.p.roots.bundle.contains(filepath.Clean(abs)) || e.p.roots.bundle.contains(realPath(abs)))
}

type handler func(prog string, rest []arg, cx cmdCtx)

func (e *eval) handlers() map[string]handler {
	return map[string]handler{
		"cd": e.cd, "pushd": e.cd,
		"popd":   func(string, []arg, cmdCtx) {},
		"eval":   e.evalBuiltin,
		"trap":   e.trap,
		"source": e.source, ".": e.source,
		"git": e.git,
		"gh":  e.forge, "glab": e.forge,
		"node": e.node, "nodejs": e.node, "bun": e.bun, "deno": e.deno,
		"perl": e.inlineFlag("-e -E"), "ruby": e.inlineFlag("-e"), "php": e.inlineFlag("-r"),
		"lua": e.inlineFlag("-e"), "luajit": e.inlineFlag("-e"), "rscript": e.inlineFlag("-e"), "r": e.inlineFlag("-e"),
		"awk": e.awk, "gawk": e.awk, "mawk": e.awk, "nawk": e.awk,
		"osascript": e.askUndecidable, "open": e.askUndecidable, "parallel": e.askUndecidable,
		"pwsh": e.askUndecidable, "powershell": e.askUndecidable, "expect": e.askUndecidable,
		"xargs": e.xargs, "find": e.find,
		"rm": e.rm, "unlink": e.rm, "rmdir": e.rm, "srm": e.rm, "shred": e.rm, "trash": e.rm,
		"mv": e.mv, "cp": e.cp, "ln": e.cp, "install": e.cp, "ditto": e.cp, "gcp": e.cp,
		"touch": e.writeAll(0, "-t -d -r"), "mkdir": e.writeAll(0, "-m --mode"), "mkfifo": e.writeAll(0, "-m"),
		"tee": e.writeAll(0, ""), "truncate": e.writeAll(0, "-s --size -r --reference"),
		"chmod": e.writeAll(1, ""), "chown": e.writeAll(1, ""), "chgrp": e.writeAll(1, ""), "chflags": e.writeAll(1, ""),
		"dd": e.dd, "sed": e.sed, "gsed": e.sed, "curl": e.curl, "wget": e.wget,
		"security": e.security, "launchctl": e.launchctl, "defaults": e.defaults, "crontab": e.crontab,
		"diskutil": e.askOutside, "dscl": e.askOutside, "networksetup": e.askOutside, "systemsetup": e.askOutside,
		"pmset": e.askOutside, "nvram": e.askOutside, "csrutil": e.askOutside, "spctl": e.askOutside,
		"tccutil": e.askOutside, "scutil": e.askOutside, "chsh": e.askOutside, "passwd": e.askOutside,
		"mount": e.askOutside, "umount": e.askOutside, "profiles": e.askOutside, "kextload": e.askOutside,
		"su":         e.su,
		"ssh-keygen": e.credentialTool, "ssh-add": e.credentialTool, "ssh-copy-id": e.credentialTool,
		"ssh": e.remote, "scp": e.scp, "sftp": e.askUpload, "mosh": e.remote, "sshpass": e.remote, "autossh": e.remote,
		"rsync": e.rsync,
		"tar":   e.tar, "bsdtar": e.tar, "gtar": e.tar,
		"kubectl": e.kubectl, "oc": e.kubectl, "kubecolor": e.kubectl, "k3s": e.k3s, "microk8s": e.k3s,
		"helm": e.helm, "argocd": e.argocd,
		"terraform":  e.subDeploy("apply destroy import taint untaint force-unlock state workspace login"),
		"tofu":       e.subDeploy("apply destroy import taint untaint force-unlock state workspace login"),
		"pulumi":     e.subDeploy("up update destroy import refresh cancel stack login"),
		"cdk":        e.subDeploy("deploy destroy bootstrap"),
		"sam":        e.subDeploy("deploy delete sync publish"),
		"serverless": e.subDeploy("deploy remove rollback"), "sls": e.subDeploy("deploy remove rollback"),
		"fly": e.subDeploy("deploy launch destroy scale secrets apps machine volumes"), "flyctl": e.subDeploy("deploy launch destroy scale secrets apps machine volumes"),
		"netlify":    e.subDeploy("deploy sites:create sites:delete env:set"),
		"firebase":   e.subDeploy("deploy hosting:disable functions:delete"),
		"wrangler":   e.subDeploy("deploy publish delete secret rollback"),
		"eas":        e.subDeploy("submit build update"),
		"goreleaser": e.subDeploy("release"),
		"twine":      e.subDeploy("upload register"),
		"vercel":     e.vercel,
		"heroku":     e.askDeploy, "aws": e.aws, "gsutil": e.gsutil, "rclone": e.rclone, "gcloud": e.askDeploy, "az": e.askDeploy, "doctl": e.askDeploy,
		"ansible": e.askDeploy, "ansible-playbook": e.askDeploy, "fastlane": e.askDeploy, "kamal": e.askDeploy,
		"cap": e.askDeploy, "skaffold": e.askDeploy,
		"xcrun":  e.xcrun,
		"docker": e.docker, "podman": e.docker,
		"psql": e.sqlClient("-c --command"), "mysql": e.sqlClient("-e --execute"), "mariadb": e.sqlClient("-e --execute"),
		"clickhouse-client": e.sqlClient("-q --query"), "cqlsh": e.sqlClient("-e --execute"), "sqlcmd": e.sqlClient("-Q -q"),
		"sqlite3": e.sqlite, "duckdb": e.sqlite, "redis-cli": e.redis, "mongosh": e.mongo, "mongo": e.mongo,
		"go": e.goTool, "npm": e.jsPM, "pnpm": e.jsPM, "yarn": e.jsPM,
		"npx": e.npx, "bunx": e.npx, "pnpx": e.npx, "uvx": e.npx, "pipx": e.pipx,
		"pip": e.pipCmd, "pip3": e.pipCmd, "uv": e.uv,
		"poetry": e.subDep("add"), "pdm": e.subDep("add"), "pipenv": e.pipenv,
		"conda": e.subDep("install"), "mamba": e.subDep("install"), "micromamba": e.subDep("install"),
		"cargo": e.cargo, "brew": e.brew, "gem": e.gem, "bundle": e.subDep("add"),
		"composer": e.subDep("require global"), "mint": e.subDep("install"),
		"apt": e.subDep("install"), "apt-get": e.subDep("install"), "yum": e.subDep("install"),
		"dnf": e.subDep("install"), "apk": e.subDep("add"), "port": e.subDep("install"),
		"swift": e.subDep("package"), "dotnet": e.subDep("add"),
		"make": e.taskRunner("-C -f --file --directory -j --jobs -l -o -W -I"), "gmake": e.taskRunner("-C -f --file --directory -j --jobs -l -o -W -I"),
		"just": e.taskRunner("-f --justfile -d --working-directory"), "task": e.taskRunner("-t --taskfile -d --dir"),
		"rake": e.taskRunner("-f"), "mage": e.taskRunner("-d -w"),
	}
}
