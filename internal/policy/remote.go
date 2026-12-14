package policy

import (
	"regexp"
	"strings"
)

// readVerbs are subcommand verbs of forge and cloud CLIs that only read.
var readVerbs = set("list ls view diff checks status download watch search browse checkout get show describe logs help version")

// forge handles gh and glab.
func (e *eval) forge(prog string, rest []arg, cx cmdCtx) {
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
		switch {
		case s1 == "release" && s2 == "upload":
			e.hit(Ask, RuleUpload, t)
		case !readVerbs[s2]:
			e.hit(Ask, RuleDeploy, t)
		}
	case "gist", "snippet":
		switch {
		case s2 == "create" || s2 == "new" || s2 == "edit":
			e.hit(Ask, RuleUpload, t)
		case !readVerbs[s2]:
			e.hit(Ask, RulePush, t)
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
			e.fold = e.p.folderAt(cx.st.cwd)
			if e.fold.Kind == WorkspacePlain {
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

func (e *eval) askUpload(prog string, _ []arg, _ cmdCtx) {
	e.hit(Ask, RuleUpload, prog)
}

// hostSpec is an scp or rsync operand on another host: host:path,
// user@host:path, host::module or a URL.
var hostSpec = regexp.MustCompile(`^([a-z][a-z0-9+.-]*://|[^/.~][^/]*:)`)

// sendsToRemote reports whether a copy command sends local data to a remote
// location: some remote operand follows a local (or not literal) one.
func sendsToRemote(operands []arg, remote func(string) bool) bool {
	local := false
	for _, a := range operands {
		r := a.lit && remote(a.s)
		if r && local {
			return true
		}
		local = local || !r
	}
	return false
}

func anyRemote(operands []arg, remote func(string) bool) bool {
	for _, a := range operands {
		if !a.lit || remote(a.s) {
			return true
		}
	}
	return false
}

// scp to a host is an upload; from a host it still contacts the server
// (Ask, deploy) and writes the local destination.
func (e *eval) scp(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-c -D -F -i -J -l -o -P -S -X")
	if sendsToRemote(p.pos, hostSpec.MatchString) {
		e.hit(Ask, RuleUpload, prog)
		return
	}
	e.hit(Ask, RuleDeploy, prog)
	if n := len(p.pos); n >= 2 && p.pos[n-1].lit && !hostSpec.MatchString(p.pos[n-1].s) {
		e.targets(prog, p.pos[n-1:], accWrite, cx)
	}
}

func (e *eval) rsync(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-e --rsh --exclude --include --filter -f --exclude-from --include-from --files-from --log-file --password-file --rsync-path --backup-dir --temp-dir -T --partial-dir")
	if sendsToRemote(p.pos, hostSpec.MatchString) {
		e.hit(Ask, RuleUpload, "rsync")
		return
	}
	if anyRemote(p.pos, hostSpec.MatchString) {
		e.hit(Ask, RuleDeploy, "rsync")
		return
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

// aws: copying local files to s3:// is an upload; every other aws command
// may change cloud resources.
func (e *eval) aws(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "--profile --region --endpoint-url --output --query --ca-bundle --color --cli-read-timeout --cli-connect-timeout")
	s1, _ := p.word(0)
	s2, _ := p.word(1)
	s3 := func(s string) bool { return strings.HasPrefix(strings.ToLower(s), "s3://") }
	if s1 == "s3" && set("cp sync mv")[s2] && sendsToRemote(p.pos[2:], s3) {
		e.hit(Ask, RuleUpload, "aws s3 "+s2)
		return
	}
	e.hit(Ask, RuleDeploy, cmdTarget(prog, rest))
}

var gsutilRead = set("ls cat du stat hash version ver help signurl")

// gsutil: copies to gs:// are uploads, other changes to buckets are Ask.
func (e *eval) gsutil(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-o -h -u -i")
	sub, _ := p.word(0)
	gs := func(s string) bool { return strings.HasPrefix(strings.ToLower(s), "gs://") }
	e.cloudCopy(prog, sub, p, set("cp mv rsync")[sub], gsutilRead[sub], gs, cx)
}

var (
	rcloneRead   = set("ls lsd lsl lsf lsjson cat size check cryptcheck md5sum sha1sum hashsum version help listremotes about tree ncdu")
	rcloneRemote = regexp.MustCompile(`^(:|[^/.~][^/]*:)`)
)

// rclone: copies to a configured remote ("name:path") are uploads.
func (e *eval) rclone(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "--config --transfers --checkers --include --exclude --filter --include-from --exclude-from --filter-from --files-from --log-file --log-level --bwlimit --max-age --min-age --max-size --min-size --backup-dir --suffix")
	sub, _ := p.word(0)
	e.cloudCopy(prog, sub, p, set("copy copyto sync move moveto bisync")[sub], rcloneRead[sub], rcloneRemote.MatchString, cx)
}

// cloudCopy grades a bucket tool: copy subcommands upload when a remote
// operand follows a local one, copy between remotes changes the service,
// a download writes its local destination; read-only subcommands are
// fine and anything else may change the service.
func (e *eval) cloudCopy(prog, sub string, p parsed, copying, read bool, remote func(string) bool, cx cmdCtx) {
	t := prog + " " + safeWord(sub)
	switch {
	case copying:
		ops := p.pos[1:]
		n := len(ops)
		switch {
		case sendsToRemote(ops, remote):
			e.hit(Ask, RuleUpload, t)
		case n == 0 || !ops[n-1].lit || remote(ops[n-1].s):
			e.hit(Ask, RuleDeploy, t)
		default:
			// A download: every local operand after the first remote one may
			// be the destination (an option value we do not know is one too).
			var dst []arg
			for i, a := range ops {
				if a.lit && remote(a.s) {
					dst = nil
					for _, b := range ops[i+1:] {
						if !b.lit || !remote(b.s) {
							dst = append(dst, b)
						}
					}
					break
				}
			}
			if dst == nil {
				dst = ops[n-1:] // local to local
			}
			e.targets(prog, dst, accWrite, cx)
		}
	case read:
	default:
		e.hit(Ask, RuleDeploy, t)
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
func (e *eval) sqlite(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-cmd -separator -newline -nullvalue")
	stmts := p.val("-cmd")
	if len(p.pos) > 1 {
		stmts = append(stmts, p.pos[1:]...)
	}
	write := len(stmts) == 0
	for _, s := range stmts {
		write = write || !s.lit || !readOnlySQL(s.s)
	}
	if !write {
		return
	}
	e.hit(Ask, RuleDataWrite, prog)
	if len(p.pos) > 0 && p.pos[0].lit {
		e.workSitePath(p.pos[0].s, cx.st.cwd, accWrite, prog) // AgentRelay's own database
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
