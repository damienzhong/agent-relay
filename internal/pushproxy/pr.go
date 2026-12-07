package pushproxy

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"strings"

	"mvdan.cc/sh/v3/expand"
	"mvdan.cc/sh/v3/syntax"
)

// openPR runs after a successful push. GitHub remotes get gh pr create
// when gh is on the recorded PATH and logged in, and a compare link
// otherwise; other hosts get the first link their push output printed
// (only GitHub PRs are opened for now, glab mr create included).
func (p *Proxy) openPR(ctx context.Context, req Request, res Result, pushed, remoteLink string) Result {
	res.OK = true
	owner, name, ok := githubRepo(remoteURL(ctx, req.Repo, res.Remote))
	if !ok {
		if remoteLink != "" {
			res.WebURL = remoteLink
			res.Message = pushed + "，远端不是 GitHub，没有代开 PR，在网页上开：" + remoteLink
		} else {
			res.Message = pushed + "，远端不是 GitHub，没有代开 PR，分支是 " + res.Branch
		}
		return res
	}
	compare := compareURL(owner, name, req.DefaultBranch, res.Branch)
	gh := p.GH
	if gh == "" {
		gh = lookPath("gh", req.PATH)
	}
	if gh == "" {
		res.WebURL = compare
		res.Message = pushed + "，本机没有 gh，没有开 PR，在网页上开：" + compare
		return res
	}
	if _, _, err := runCmd(ghCommand(ctx, gh, req.PATH, "auth", "status", "--hostname", "github.com")); err != nil {
		res.WebURL = compare
		res.Message = pushed + "，gh 没有登录 GitHub（gh auth status 没通过），没有开 PR，在网页上开：" + compare
		return res
	}
	title, body := prText(req.Command)
	if title == "" {
		title = fmt.Sprintf("#%d", req.Number)
	}
	if body == "" {
		body = req.Conclusion
	}
	stdout, stderr, err := runCmd(ghCommand(ctx, gh, req.PATH, "pr", "create", "--repo", "github.com/"+owner+"/"+name,
		"--head", res.Branch, "--base", req.DefaultBranch, "--title", title, "--body", body))
	if err != nil {
		reason := redact(stderr)
		if reason == "" {
			reason = redact(err.Error())
		}
		res.OK, res.Code, res.WebURL = false, CodePRFailed, compare
		res.Message = pushed + "，开 PR 失败：" + reason + "，没有重试，可以在网页上开：" + compare
		return res
	}
	res.PRURL = redact(httpsLink.FindString(stdout))
	res.Message = pushed + "，已开 PR：" + res.PRURL
	if res.PRURL == "" {
		res.Message = pushed + "，已开 PR"
	}
	return res
}

// ghCommand runs gh with the recorded PATH, without the GIT_* variables
// AgentRelay's environment may have, and from /: gh runs git in its working
// directory, which must not be the workspace (the AI can change its .git)
// and cannot become a repository without root.
func ghCommand(ctx context.Context, gh, pathList string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, gh, args...)
	cmd.Dir = "/"
	var env []string
	for _, kv := range os.Environ() {
		k, _, _ := strings.Cut(kv, "=")
		if strings.HasPrefix(k, "GIT_") || k == "PATH" || k == "GH_PROMPT_DISABLED" {
			continue
		}
		env = append(env, kv)
	}
	if pathList == "" {
		pathList = os.Getenv("PATH")
	}
	cmd.Env = append(env, "PATH="+pathList, "GH_PROMPT_DISABLED=1")
	return cmd
}

// lookPath finds an executable name in the absolute directories of
// pathList (the recorded PATH, not AgentRelay's own).
func lookPath(name, pathList string) string {
	for _, dir := range filepath.SplitList(pathList) {
		if !filepath.IsAbs(dir) {
			continue
		}
		p := filepath.Join(dir, name)
		if fi, err := os.Stat(p); err == nil && fi.Mode().IsRegular() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

var githubURLs = []*regexp.Regexp{
	regexp.MustCompile(`^(?i:https?|ssh|git)://(?:[^/@]*@)?(?i:github\.com|ssh\.github\.com)(?::\d+)?/([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`),
	regexp.MustCompile(`^(?:[^/@:]+@)?(?i:github\.com):/?([A-Za-z0-9-]+)/([A-Za-z0-9._-]+?)(?:\.git)?/?$`),
}

// githubRepo returns the owner and repository of a github.com remote URL
// (HTTPS, SSH or scp-like); ok is false for any other host.
func githubRepo(u string) (owner, name string, ok bool) {
	for _, re := range githubURLs {
		if m := re.FindStringSubmatch(u); m != nil && m[2] != "." && m[2] != ".." {
			return m[1], m[2], true
		}
	}
	return "", "", false
}

// compareURL is GitHub's page for opening a PR from head into base.
func compareURL(owner, name, base, head string) string {
	return "https://github.com/" + owner + "/" + name + "/compare/" + escapeRef(base) + "..." + escapeRef(head) + "?expand=1"
}

func escapeRef(ref string) string {
	parts := strings.Split(ref, "/")
	for i, p := range parts {
		parts[i] = url.PathEscape(p)
	}
	return strings.Join(parts, "/")
}

var shells = map[string]bool{"sh": true, "bash": true, "zsh": true, "dash": true, "ksh": true}

// maxDepth bounds how deep prText looks into sh -c scripts.
const maxDepth = 3

// prText returns the title and body given to the first gh pr create or
// glab mr create in command (gh -t/--title, -b/--body; glab -t/--title,
// -d/--description), looking into sh -c scripts such as Codex's
// /bin/zsh -lc '...'. Only literal values count: a value with $, `...` or
// $(...) in it, and --body-file, are ignored (AgentRelay never reads a file
// the AI names), and the default is used instead.
func prText(command string) (title, body string) {
	title, body, _ = prTextIn(command, 0)
	return title, body
}

func prTextIn(src string, depth int) (title, body string, found bool) {
	f, err := syntax.NewParser(syntax.Variant(syntax.LangBash)).Parse(strings.NewReader(src), "")
	if err != nil {
		if f, err = syntax.NewParser(syntax.Variant(syntax.LangZsh)).Parse(strings.NewReader(src), ""); err != nil {
			return "", "", false
		}
	}
	syntax.Walk(f, func(n syntax.Node) bool {
		call, ok := n.(*syntax.CallExpr)
		if found || !ok {
			return !found
		}
		words := make([]word, len(call.Args))
		for i, w := range call.Args {
			words[i] = literal(w)
		}
		if len(words) == 0 || !words[0].lit {
			return true
		}
		prog := strings.ToLower(path.Base(words[0].s))
		switch {
		case shells[prog] && depth < maxDepth:
			if script, ok := inlineScript(words[1:]); ok {
				title, body, found = prTextIn(script, depth+1)
			}
		case prog == "gh" && sub(words, "pr", "create", "new"):
			title, body, found = flagValue(words[3:], "-t", "--title"), flagValue(words[3:], "-b", "--body"), true
		case prog == "glab" && sub(words, "mr", "create", "new"):
			title, body, found = flagValue(words[3:], "-t", "--title"), flagValue(words[3:], "-d", "--description"), true
		}
		return !found
	})
	return title, body, found
}

type word struct {
	s   string
	lit bool
}

// literal is the value of a word made only of plain text and quotes.
func literal(w *syntax.Word) word {
	for _, part := range w.Parts {
		switch p := part.(type) {
		case *syntax.Lit, *syntax.SglQuoted:
		case *syntax.DblQuoted:
			for _, q := range p.Parts {
				if _, ok := q.(*syntax.Lit); !ok {
					return word{}
				}
			}
		default:
			return word{}
		}
	}
	s, err := expand.Literal(nil, w)
	return word{s: s, lit: err == nil}
}

// sub reports whether words are <prog> <group> <one of verbs> ...
func sub(words []word, group string, verbs ...string) bool {
	if len(words) < 3 || !words[1].lit || !words[2].lit || words[1].s != group {
		return false
	}
	for _, v := range verbs {
		if words[2].s == v {
			return true
		}
	}
	return false
}

// inlineScript returns the script of sh -c (also -lc, -ec, ...).
func inlineScript(args []word) (string, bool) {
	for i, a := range args {
		if !a.lit || !strings.HasPrefix(a.s, "-") || strings.HasPrefix(a.s, "--") {
			return "", false
		}
		if strings.ContainsRune(a.s, 'c') {
			if i+1 < len(args) && args[i+1].lit {
				return args[i+1].s, true
			}
			return "", false
		}
	}
	return "", false
}

// flagValue returns the last literal value of a string flag (-t v, -tv,
// --title v, --title=v) before "--"; "" when it is missing or not literal.
func flagValue(args []word, short, long string) string {
	value := ""
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a.lit && a.s == "--" {
			break
		}
		switch {
		case !a.lit:
		case a.s == short || a.s == long:
			value = ""
			if i+1 < len(args) {
				i++
				if args[i].lit {
					value = args[i].s
				}
			}
		case strings.HasPrefix(a.s, long+"="):
			value = strings.TrimPrefix(a.s, long+"=")
		case strings.HasPrefix(a.s, short) && !strings.HasPrefix(a.s, "--"):
			value = strings.TrimPrefix(a.s, short)
		}
	}
	return value
}
