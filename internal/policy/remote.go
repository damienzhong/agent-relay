package policy

import (
	"regexp"
	"strings"
)

// readVerbs are subcommand verbs of forge and cloud CLIs that only read.
var readVerbs = set("list ls view diff checks status download watch search browse checkout get show describe logs help version")

// forge handles gh and glab.
func (e *eval) forge(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-R --repo -H --hostname -X --method -f -F --field --raw-field --input -q --jq -t --template -b --body -B --base --head -T --title")
	s1, ok := p.word(0)
	if !ok {
		if len(p.pos) > 0 {
			e.hit(Ask, RuleUndecidable, prog)
		}
		return
	}
	s2, _ := p.word(1)
	t := cmdTarget(prog, rest)
	switch s1 {
	case "api":
		e.hit(Ask, RulePush, prog+" api")
	case "auth":
		if s2 != "status" || p.has("-t", "--show-token") {
			e.hit(Deny, RuleCredential, t)
		}
	case "release", "workflow", "run", "secret", "variable", "deployment", "ci", "environment", "cache":
		if !readVerbs[s2] {
			e.hit(Ask, RuleDeploy, t)
		}
	case "extension", "ext":
		if s2 == "install" || s2 == "upgrade" {
			e.hit(Ask, RuleDependency, t)
		}
	case "status", "search", "browse", "help", "version", "completion", "config", "alias":
	case "repo":
		if s2 != "clone" && !readVerbs[s2] {
			e.hit(Ask, RulePush, t)
		}
	case "pr", "mr":
		switch {
		case s2 == "create" || s2 == "new":
			if e.p.env.WorkspaceKind == WorkspacePlain {
				e.hit(Deny, RulePushPlain, t)
				return
			}
			// PushProxy pushes the task branch and opens the PR against the
			// default branch; the command's own flags are not used.
			e.proxyHit(ProxyPR, "origin", false, t)
		case s2 == "merge":
			// Merging writes the PR's base branch on the remote, normally
			// the default branch: AI merging into the default branch.
			e.hit(Deny, RulePushDefault, t)
		case !readVerbs[s2]:
			e.hit(Ask, RulePush, t)
		}
	default:
		if !readVerbs[s2] {
			e.hit(Ask, RulePush, t)
		}
	}
}

func (e *eval) remote(prog string, _ []arg, _ cmdCtx) {
	e.hit(Ask, RuleDeploy, prog)
}

var rsyncRemote = regexp.MustCompile(`^(rsync://|[^/.~][^/]*:)`)

func (e *eval) rsync(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-e --rsh --exclude --include --filter -f --exclude-from --include-from --files-from --log-file --password-file --rsync-path --backup-dir --temp-dir -T --partial-dir")
	for _, a := range p.pos {
		if !a.lit || rsyncRemote.MatchString(a.s) {
			e.hit(Ask, RuleDeploy, "rsync")
			return
		}
	}
	if len(p.pos) >= 2 {
		acc := accWrite
		for _, o := range p.opts {
			if strings.HasPrefix(o, "--delete") || o == "--remove-source-files" {
				acc = accDeleteTree
			}
		}
		e.targets(prog, p.pos[len(p.pos)-1:], acc, cx)
	}
}

var kubectlRead = set("get describe logs top explain api-resources api-versions version cluster-info diff wait events auth completion kustomize options plugin")

func (e *eval) kubectl(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-n --namespace --context --cluster --kubeconfig -s --server --token --user --as --as-group --request-timeout -l --selector -o --output -f --filename -c --container --field-selector")
	verb, ok := p.word(0)
	if !ok {
		if len(p.pos) > 0 {
			e.hit(Ask, RuleDeploy, prog)
		}
		return
	}
	if kubectlRead[verb] {
		return
	}
	if verb == "config" {
		if s2, _ := p.word(1); set("view get-contexts current-context get-clusters get-users")[s2] {
			return
		}
	}
	e.hit(Ask, RuleDeploy, prog+" "+safeWord(verb))
}

func (e *eval) k3s(prog string, rest []arg, cx cmdCtx) {
	if len(rest) > 0 && rest[0].lit && rest[0].s == "kubectl" {
		e.kubectl("kubectl", rest[1:], cx)
		return
	}
	e.hit(Ask, RuleDeploy, prog)
}

func (e *eval) helm(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-n --namespace --kube-context --kubeconfig -f --values --set --version")
	s1, _ := p.word(0)
	switch {
	case set("install upgrade uninstall delete del rollback push test registry")[s1]:
		e.hit(Ask, RuleDeploy, "helm "+s1)
	case s1 == "repo" || s1 == "plugin":
		if s2, _ := p.word(1); set("add install update")[s2] {
			e.hit(Ask, RuleDependency, "helm "+s1+" "+s2)
		}
	}
}

func (e *eval) argocd(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--server --auth-token --grpc-web-root-path -o --output")
	s1, _ := p.word(0)
	s2, _ := p.word(1)
	if set("version context completion help")[s1] {
		return
	}
	if !readVerbs[s2] && !set("history manifests resources wait")[s2] {
		e.hit(Ask, RuleDeploy, cmdTarget(prog, rest))
	}
}

// subDeploy builds a handler that asks for the listed subcommands.
func (e *eval) subDeploy(subs string) handler {
	m := set(subs)
	return func(prog string, rest []arg, _ cmdCtx) {
		p := parseArgs(rest, "")
		if s, ok := p.word(0); ok && m[s] {
			e.hit(Ask, RuleDeploy, prog+" "+safeWord(s))
		}
	}
}

// vercel deploys when run without a subcommand.
func (e *eval) vercel(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--token --scope -t -S --cwd")
	s, _ := p.word(0)
	if !set("dev build whoami ls list logs inspect help pull link env")[s] || p.has("--prod") {
		e.hit(Ask, RuleDeploy, "vercel")
	}
}

func (e *eval) xcrun(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--sdk --toolchain")
	switch s, _ := p.word(0); s {
	case "altool", "iTMSTransporter":
		e.hit(Ask, RuleDeploy, "xcrun "+s)
	case "notarytool":
		if s2, _ := p.word(1); s2 != "history" && s2 != "info" && s2 != "log" {
			e.hit(Ask, RuleDeploy, "xcrun notarytool")
		}
	}
}

func (e *eval) docker(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-H --host --context -c --config -f --file -t --tag --platform -p -e --env -v --volume --name -w --workdir --network --mount -u --user --entrypoint")
	if len(p.val("-H", "--host", "--context")) > 0 {
		e.hit(Ask, RuleDeploy, prog+" -H")
	}
	s1, _ := p.word(0)
	s2, _ := p.word(1)
	t := cmdTarget(prog, rest)
	switch {
	case s1 == "login" || s1 == "logout":
		e.hit(Deny, RuleCredential, t)
	case s1 == "push", s1 == "compose" && s2 == "push", p.has("--push"):
		e.hit(Ask, RuleDeploy, t)
	case set("rm rmi")[s1], s1 == "compose" && s2 == "down" && (p.has("-v", "--volumes") || p.short('v')),
		set("volume system image container builder network buildx")[s1] && set("rm prune")[s2]:
		e.hit(Ask, RuleDelete, t)
	}
}

// Data clients: inline statements that only read are fine; writes, script
// files and stdin are Ask.
var (
	sqlWrite = regexp.MustCompile(`(?i)\b(insert|update|delete|drop|alter|truncate|create|replace|merge|upsert|grant|revoke|rename|attach|detach|vacuum|reindex|copy|load|call|exec|execute|do|lock|import)\b`)
	sqlRead  = regexp.MustCompile(`(?i)^\s*(select|show|explain|describe|desc|with|values|table|pragma\s+\w+\s*;?\s*$|\\(d\S*|l\+?|x|conninfo|timing|\?|q)\b|\.(tables|schema|indexes|indices|mode|headers|header|databases|dbinfo|show|help|quit|exit|width|nullvalue|separator|timer|eqp|stats|fullschema|lint)\b)`)
)

func readOnlySQL(stmt string) bool {
	return sqlRead.MatchString(stmt) && !sqlWrite.MatchString(stmt)
}

func (e *eval) sqlClient(inline string) handler {
	flags := strings.Fields(inline)
	return func(prog string, rest []arg, _ cmdCtx) {
		p := parseArgs(rest, inline+" -h --host -p --port -U --username -u --user -d --dbname -D --database -f --file -P --password -S --socket")
		stmts := p.val(flags...)
		if len(stmts) == 0 || len(p.val("-f", "--file")) > 0 {
			e.hit(Ask, RuleDataWrite, prog)
			return
		}
		for _, s := range stmts {
			if !s.lit || !readOnlySQL(s.s) {
				e.hit(Ask, RuleDataWrite, prog)
				return
			}
		}
	}
}

// sqlite3 DB [SQL...]: statements follow the database file.
func (e *eval) sqlite(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-cmd -separator -newline -nullvalue")
	stmts := p.val("-cmd")
	if len(p.pos) > 1 {
		stmts = append(stmts, p.pos[1:]...)
	}
	if len(stmts) == 0 {
		e.hit(Ask, RuleDataWrite, prog)
		return
	}
	for _, s := range stmts {
		if !s.lit || !readOnlySQL(s.s) {
			e.hit(Ask, RuleDataWrite, prog)
			return
		}
	}
}

var redisRead = set(`get mget keys scan hget hgetall hkeys hvals hlen hexists hscan hmget lrange llen lindex smembers scard
	sismember sscan zrange zrevrange zrangebyscore zcard zscore zscan ttl pttl type exists strlen info ping dbsize
	time echo xrange xlen xinfo pubsub lastsave role memory object`)

func (e *eval) redis(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-h -p -a -n -u -s --user --pass --tls --cacert -r -i --eval")
	cmd, ok := p.word(0)
	if !ok || len(p.val("--eval")) > 0 || !redisRead[strings.ToLower(cmd)] {
		e.hit(Ask, RuleDataWrite, prog)
	}
}

var mongoWrite = regexp.MustCompile(`(?i)(insert|update|delete|remove|drop|replace|rename|create|bulkwrite|findandmodify|findoneand)`)

func (e *eval) mongo(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--eval -f --file --host --port -u --username -p --password")
	evals := p.val("--eval")
	if len(evals) == 0 {
		e.hit(Ask, RuleDataWrite, prog)
		return
	}
	for _, s := range evals {
		if !s.lit || mongoWrite.MatchString(s.s) {
			e.hit(Ask, RuleDataWrite, prog)
			return
		}
	}
}

// safeWord keeps a subcommand word for a target, or "?" if it looks like data.
func safeWord(s string) string {
	if isWord(s) {
		return s
	}
	return "?"
}
