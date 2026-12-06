package pushproxy

import (
	"bytes"
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"syscall"
	"time"
	"unicode"
	"unicode/utf8"

	"agentrelay/internal/worktree"
)

// noIndex keeps git away from the user's .git/index; no call here needs an
// index.
var noIndex = []string{"GIT_INDEX_FILE=/dev/null"}

// remoteNames lists the remotes configured in the repository.
func remoteNames(ctx context.Context, r worktree.Repo) (map[string]bool, error) {
	stdout, stderr, err := runCmd(r.Command(ctx, false, noIndex, "remote"))
	if err != nil {
		return nil, fmt.Errorf("git remote: %v: %s", err, stderr)
	}
	names := map[string]bool{}
	for _, name := range strings.Fields(stdout) {
		names[name] = true
	}
	return names, nil
}

// remoteURL is the remote's fetch URL with insteadOf rewrites applied.
func remoteURL(ctx context.Context, r worktree.Repo, remote string) string {
	stdout, _, err := runCmd(r.Command(ctx, false, noIndex, "remote", "get-url", remote))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(stdout)
}

// pushArgs are the only push AgentRelay makes. --no-verify, --no-signed,
// --no-follow-tags and --recurse-submodules=no override the user's config
// (a pre-push hook, push.gpgSign, push.followTags, push.recurseSubmodules),
// so nothing but the task branch leaves and no gpg prompt can block.
// core.askPass is cleared as well: there is no terminal or user to answer,
// and the credential helper from the system config stays in effect.
func pushArgs(remote, branch string) []string {
	ref := "refs/heads/" + branch
	return []string{"-c", "core.askPass=", "push", "--porcelain", "--no-verify", "--no-signed", "--no-follow-tags",
		"--recurse-submodules=no", remote, ref + ":" + ref}
}

type pushOutcome struct {
	upToDate   bool
	remoteLink string // the first https:// link on a remote: line
	code       string // "" when the remote branch has the commit
	message    string // with code, except CodeTimeout
}

// push runs the hardened push with the system config (the credential
// helper is configured there), GIT_TERMINAL_PROMPT=0 and without
// GIT_ASKPASS or SSH_ASKPASS, and reads git's porcelain status for the ref.
// It reads only the shared object store: no GIT_OBJECT_DIRECTORY.
func push(ctx context.Context, r worktree.Repo, remote, branch string) pushOutcome {
	args := pushArgs(remote, branch)
	stdout, stderr, err := runCmd(r.Command(ctx, true, noIndex, args...))
	out := pushOutcome{remoteLink: remoteLink(stderr)}
	flag, summary, reason, found := refStatus(stdout, args[len(args)-1])
	switch {
	case found && flag == '!':
		out.code = CodeRejected
		switch {
		case summary == "[remote rejected]" || summary == "[remote failure]":
			out.code = CodeRemoteRejected
		case reason == "non-fast-forward" || reason == "fetch first":
			out.code = CodeNonFastForward
		}
		out.message = fmt.Sprintf("推送被拒绝（%s），没有重试", redact(strings.TrimSpace(summary+" "+reason)))
	case found: // the remote branch has the commit, even if git was stopped afterwards
		out.upToDate = flag == '='
	case ctx.Err() != nil: // stopped before git reported: the remote may or may not have the commit
		out.code = CodeTimeout
	default:
		detail := gitError(stderr)
		if detail == "" && err != nil {
			detail = err.Error()
		}
		out.code = CodePushFailed
		out.message = fmt.Sprintf("推送失败：%s，没有重试", detail)
	}
	return out
}

// refStatus finds the porcelain line "<flag>\t<from>:<to>\t<summary>
// (<reason>)" for refspec.
func refStatus(stdout, refspec string) (flag byte, summary, reason string, found bool) {
	for _, line := range strings.Split(stdout, "\n") {
		parts := strings.SplitN(line, "\t", 3)
		if len(parts) != 3 || len(parts[0]) != 1 || parts[1] != refspec {
			continue
		}
		summary, reason, _ = strings.Cut(parts[2], " (")
		return parts[0][0], summary, strings.TrimSuffix(reason, ")"), true
	}
	return 0, "", "", false
}

var httpsLink = regexp.MustCompile(`https://[^\s'"<>\x00-\x1f\x7f]+`)

// remoteLink returns the first https:// link the remote printed (GitLab,
// Bitbucket and GitHub print where to open a PR for a new branch).
func remoteLink(stderr string) string {
	for _, line := range strings.Split(stderr, "\n") {
		if rest, ok := strings.CutPrefix(line, "remote:"); ok {
			if link := httpsLink.FindString(rest); link != "" {
				return redact(strings.TrimRight(link, ".,;:)]"))
			}
		}
	}
	return ""
}

// gitError picks the line that says why git failed: the last fatal: or
// error: line other than the generic "failed to push some refs".
func gitError(stderr string) string {
	var last string
	for _, line := range strings.Split(stderr, "\n") {
		line = strings.TrimSpace(line)
		if (strings.HasPrefix(line, "fatal:") || strings.HasPrefix(line, "error:")) && !strings.Contains(line, "failed to push some refs") {
			last = line
		}
	}
	return redact(last)
}

var userinfo = regexp.MustCompile(`([A-Za-z][A-Za-z0-9+.-]*://)[^/@\s]*@`)

const maxText = 300

// redact makes remote or git output fit for the card and the AI: user
// names and tokens in URLs removed, control characters and runs of
// whitespace collapsed to one space, at most maxText runes.
func redact(s string) string {
	s = userinfo.ReplaceAllString(s, "$1")
	var b strings.Builder
	space := false
	n := 0
	for _, r := range s {
		if r == utf8.RuneError || unicode.IsControl(r) || unicode.IsSpace(r) {
			space = b.Len() > 0
			continue
		}
		if n >= maxText {
			b.WriteString("…")
			break
		}
		if space {
			b.WriteByte(' ')
			n++
			space = false
		}
		b.WriteRune(r)
		n++
	}
	return b.String()
}

// maxOutput bounds what is kept of a command's stdout and stderr.
const maxOutput = 64 << 10

type capped struct{ bytes.Buffer }

func (c *capped) Write(p []byte) (int, error) {
	if room := maxOutput - c.Len(); room > 0 {
		c.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// runCmd runs cmd in a new session, so it has no controlling terminal to
// prompt on (ssh, a credential helper); when its context ends the whole
// process group is killed, not just git.
func runCmd(cmd *exec.Cmd) (stdout, stderr string, err error) {
	var out, errOut capped
	cmd.Stdout, cmd.Stderr = &out, &errOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err = cmd.Run()
	return out.String(), errOut.String(), err
}
