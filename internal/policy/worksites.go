package policy

import (
	"path/filepath"
	"regexp"
	"strings"
)

// RuleWorkSites: going around 工作站点 (internal/wt) while it is on —
// reading where the sites' logins are kept, changing the sites list, the
// skill or AgentRelay itself, or reaching a registered site with a
// network tool of its own instead of agentrelay wt. It is Deny in every
// mode: Env.Loose does not soften it, and the scheduler refuses it under
// 完全权限 too, so approving can never let it through (design「多层防线」:
// 点了同意也不放行).
const RuleWorkSites = "deny.work-sites"

// WorkSites is what the policy needs of 工作站点 when it is on.
type WorkSites struct {
	// Hosts are the registered sites' host names, lower case and without
	// a port (loopback addresses are left out).
	Hosts []string
	// Secrets are where the logins are: no access at all (the dedicated
	// Chrome's profile, AgentRelay's secret file, the owner's browsers'
	// profiles and cookies).
	Secrets []string
	// Guarded may be read but not changed: the sites list, the skill,
	// AgentRelay's app, database and executor configuration.
	Guarded []string
	// Egress: the run goes out through the outbound limit's proxy
	// (internal/egress); commands that turn the proxy variables off or go
	// around them are refused.
	Egress bool
	// Direct are hosts of Hosts the AI may name in a network tool all the
	// same: the non-prod sites while the owner's 完全权限 is on.
	Direct []string
}

// proxyBypass are the usual ways around the proxy variables: assigning,
// unsetting or clearing them, the clients' own proxy flags, git's proxy
// configuration and Python's trust_env.
var proxyBypass = []*regexp.Regexp{
	regexp.MustCompile(`(?i)(^|[\s;&|(` + "`" + `'"])(export\s+)?(https?|all|no|ftp|socks)_proxy\s*=`),
	regexp.MustCompile(`(?i)\bunset\b[^;&|\n]*\b(https?|all|no|ftp|socks)_proxy\b`),
	regexp.MustCompile(`(?i)\benv\b[^;&|\n]*\s(-u\s*|--unset[= ]\s*)(https?|all|no|ftp|socks)_proxy\b`),
	regexp.MustCompile(`(?i)\benv\s+(-[a-z]+\s+)*-i\b`),
	regexp.MustCompile(`(?i)(^|\s)--(no-?proxy|proxy|https?-proxy|preproxy|socks[45][a-z-]*)(=|\s|$)`),
	regexp.MustCompile(`(?i)\bcurl\b[^;&|\n]*\s(-x|-U)(\s|$)`),
	regexp.MustCompile(`(?i)\bwget\b[^;&|\n]*\s(-Y\s*off|-e\s*use_proxy\s*=\s*(off|no))`),
	regexp.MustCompile(`(?i)\bhttps?\.(no)?proxy\b`),
	regexp.MustCompile(`(?i)trust_env\s*=\s*False|proxies\s*=\s*\{\s*\}`),
}

// egressBypass refuses a command that turns the outbound limit's proxy
// off (Env.WorkSites.Egress).
func (e *eval) egressBypass(cmd string) {
	ws := e.p.env.WorkSites
	if ws == nil || !ws.Egress {
		return
	}
	for _, re := range proxyBypass {
		if re.MatchString(cmd) {
			e.hit(Deny, RuleWorkSites, "proxy")
			return
		}
	}
}

// netClients are programs that reach a network address given on their
// command line (or in inline code: the interpreters).
var netClients = set("curl wget http https xh httpie aria2c nc ncat netcat socat telnet openssl lynx w3m links elinks " +
	"node nodejs deno bun ruby perl php osascript open lwp-request")

func newWorkRoots(ws *WorkSites) (secret, guarded []root) {
	if ws == nil {
		return nil, nil
	}
	for _, p := range ws.Secrets {
		if filepath.IsAbs(p) {
			secret = append(secret, newRoot("work-sites:login", p))
		}
	}
	for _, p := range ws.Guarded {
		if filepath.IsAbs(p) {
			guarded = append(guarded, newRoot("work-sites:guarded", p))
		}
	}
	return secret, guarded
}

// workSitePath refuses an access to where the sites' logins are, and a
// change of what keeps the AI on agentrelay wt (a delete of a folder that
// holds either included).
func (e *eval) workSitePath(path, cwd string, acc access, prog string) {
	if e.p.env.WorkSites == nil {
		return
	}
	abs, ok := e.p.expand(path, cwd)
	if !ok {
		return
	}
	forms := []string{filepath.Clean(abs), realPath(abs)}
	parent := acc == accDelete || acc == accDeleteTree || acc == accGrant
	check := func(rs []root) {
		for _, r := range rs {
			for _, f := range forms {
				if r.contains(f) || parent && r.isAncestorOf(f) {
					target := r.name
					if prog != "" {
						target = prog + ": " + r.name
					}
					e.hit(Deny, RuleWorkSites, target)
					return
				}
			}
		}
	}
	check(e.p.roots.workSecret)
	if acc.writes() {
		check(e.p.roots.workGuarded)
	}
}

// workSiteHosts refuses a network tool or inline code that names a
// registered site's host: the AI reaches the sites through agentrelay wt
// only, which holds the login and asks about writes.
func (e *eval) workSiteHosts(prog string, rest []arg) {
	ws := e.p.env.WorkSites
	if ws == nil || len(ws.Hosts) == 0 || !(netClients[prog] || pythonRe.MatchString(prog)) {
		return
	}
	for _, a := range rest {
		if !a.lit {
			continue
		}
		if h := mentionedHost(a.s, ws.Hosts); h != "" && !contains(ws.Direct, h) {
			e.hit(Deny, RuleWorkSites, prog+" "+h)
			return
		}
	}
}

// mentionedHost returns the first of hosts that s names as a host: not
// inside a longer name (notcorp.com is not corp.com; a subdomain of it
// counts).
func mentionedHost(s string, hosts []string) string {
	ls := strings.ToLower(s)
	for _, h := range hosts {
		for i := 0; ; {
			j := strings.Index(ls[i:], h)
			if j < 0 {
				break
			}
			j += i
			end := j + len(h)
			if (j == 0 || !hostChar(ls[j-1]) || ls[j-1] == '.') && (end == len(ls) || !hostChar(ls[end]) || ls[end] == '.' && end+1 == len(ls)) {
				return h
			}
			i = j + 1
		}
	}
	return ""
}

func hostChar(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '.'
}
