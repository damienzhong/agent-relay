package pushproxy

import (
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"agentrelay/internal/policy"
)

const compare = "https://github.com/synthetic/repo/compare/main...ar/1/fix-login?expand=1"

// Guard: without gh on the recorded PATH the branch is pushed and the
// result is GitHub's compare link for opening the PR on the web.
func TestPRWithoutGH(t *testing.T) {
	f := newFixture(t)
	f.githubRemote(t)
	res := f.run(t, f.request(policy.ProxyPR, "origin"))
	if !res.OK || !res.Pushed || res.PRURL != "" || res.WebURL != compare ||
		res.Message != "已把 ar/1/fix-login 推到 origin 的同名分支，本机没有 gh，没有开 PR，在网页上开："+compare {
		t.Fatalf("result = %+v", res)
	}
	if got := refs(t, f.bare)["refs/heads/"+f.copy.Branch]; got != f.aiTip {
		t.Errorf("remote branch = %q", got)
	}
	if got := f.proxyRows(t); !slices.Equal(got, []string{"succeeded/" + compare}) {
		t.Errorf("proxy_action = %q", got)
	}
}

// Guard: gh, a fake that records its arguments, is asked whether it is
// logged in and then gets exactly gh pr create --repo <from the remote>
// --head <task branch> --base <default branch> --title --body, with the
// literal title and body of the AI's command (also inside zsh -lc, and
// glab's flags), "#<n>" and the round's conclusion otherwise. The AI's own
// --base and --body-file are not used. gh runs from / with the recorded
// PATH and no GIT_* variables.
func TestPRWithGH(t *testing.T) {
	for _, c := range []struct {
		desc, command, conclusion string
		title, body               string
	}{
		{"codex shell", "/bin/zsh -lc 'gh pr create --title \"修复登录页\" --body \"改了登录页。\n第二行\"'", "结论", "修复登录页", "改了登录页。\n第二行"},
		{"short flags", `cd /x && gh pr create -t 'Fix login' -b"body text" --base dev`, "结论", "Fix login", "body text"},
		{"none", `gh pr create`, "这一轮的结论", "#1", "这一轮的结论"},
		{"not literal", `gh pr create --title "$TITLE" --body-file /synthetic/home/.ssh/id_rsa`, "这一轮的结论", "#1", "这一轮的结论"},
		{"glab", `glab mr create -t 'MR title' --description 'MR body'`, "", "MR title", "MR body"},
	} {
		t.Run(c.desc, func(t *testing.T) {
			f := newFixture(t)
			f.githubRemote(t)
			gh := fakeGH(t)
			writeFile(t, filepath.Join(gh, "logged-in"), "")
			req := f.request(policy.ProxyPR, "origin")
			req.PATH, req.Command, req.Conclusion = gh, c.command, c.conclusion
			res := f.run(t, req)
			const pr = "https://github.com/synthetic/repo/pull/7"
			if !res.OK || !res.Pushed || res.PRURL != pr || res.WebURL != "" || res.Message != "已把 ar/1/fix-login 推到 origin 的同名分支，已开 PR："+pr {
				t.Fatalf("result = %+v", res)
			}
			want := [][]string{
				{"auth", "status", "--hostname", "github.com"},
				{"pr", "create", "--repo", "github.com/synthetic/repo", "--head", "ar/1/fix-login", "--base", "main", "--title", c.title, "--body", c.body},
			}
			if got := ghCalls(t, gh); !reflect.DeepEqual(got, want) {
				t.Errorf("gh calls =\n%q\nwant\n%q", got, want)
			}
			env := readFile(t, filepath.Join(gh, "env.log"))
			if strings.Count(env, "CWD /\n") != 2 || !strings.Contains(env, "GH_PROMPT_DISABLED=1\n") ||
				!strings.Contains(env, "PATH="+gh+"\n") || strings.Contains(env, "GIT_") {
				t.Errorf("gh environment:\n%s", env)
			}
			if got := f.proxyRows(t); !slices.Equal(got, []string{"succeeded/" + pr}) {
				t.Errorf("proxy_action = %q", got)
			}
		})
	}
}

// gh present but not logged in: no PR, the compare link. gh pr create
// failing: the push stands, the failure is reported once with gh's reason
// and the compare link, and recorded as failed.
func TestPRFallbacks(t *testing.T) {
	t.Run("gh not logged in", func(t *testing.T) {
		f := newFixture(t)
		f.githubRemote(t)
		gh := fakeGH(t)
		req := f.request(policy.ProxyPR, "origin")
		req.PATH = gh
		res := f.run(t, req)
		if !res.OK || !res.Pushed || res.PRURL != "" || res.WebURL != compare || !strings.Contains(res.Message, "gh 没有登录") {
			t.Fatalf("result = %+v", res)
		}
		if got := ghCalls(t, gh); len(got) != 1 || got[0][0] != "auth" {
			t.Errorf("gh calls = %q", got)
		}
		if got := f.proxyRows(t); !slices.Equal(got, []string{"succeeded/" + compare}) {
			t.Errorf("proxy_action = %q", got)
		}
	})
	t.Run("gh pr create fails", func(t *testing.T) {
		f := newFixture(t)
		f.githubRemote(t)
		gh := fakeGH(t)
		writeFile(t, filepath.Join(gh, "logged-in"), "")
		writeFile(t, filepath.Join(gh, "fail"), "")
		req := f.request(policy.ProxyPR, "origin")
		req.PATH = gh
		res := f.run(t, req)
		want := "已把 ar/1/fix-login 推到 origin 的同名分支，开 PR 失败：a pull request for branch \"x\" into branch \"main\" already exists: " +
			"https://github.com/synthetic/repo/pull/3，没有重试，可以在网页上开：" + compare
		if res.OK || !res.Pushed || res.Code != CodePRFailed || res.WebURL != compare || res.Message != want {
			t.Fatalf("result = %+v", res)
		}
		if got := ghCalls(t, gh); len(got) != 2 {
			t.Errorf("gh calls = %q, want auth status and one pr create", got)
		}
		if got := f.proxyRows(t); !slices.Equal(got, []string{"failed/pr_failed"}) {
			t.Errorf("proxy_action = %q", got)
		}
	})
}

// A remote that is not GitHub gets no PR, even with gh logged in: the
// result is the first https:// link of the remote: lines (GitLab-style
// here), or only the branch name.
func TestPRNotGitHub(t *testing.T) {
	const link = "https://gitlab.example.invalid/synthetic/repo/-/merge_requests/new?merge_request%5Bsource_branch%5D=ar%2F1%2Ffix-login"
	for _, c := range []struct {
		desc, hook, webURL, message string
	}{
		{"link", "echo 'To create a merge request for ar/1/fix-login, visit:'\necho '  " + link + "'\n", link,
			"已把 ar/1/fix-login 推到 origin 的同名分支，远端不是 GitHub，没有代开 PR，在网页上开：" + link},
		{"no link", "echo 'thanks'\n", "", "已把 ar/1/fix-login 推到 origin 的同名分支，远端不是 GitHub，没有代开 PR，分支是 ar/1/fix-login"},
	} {
		t.Run(c.desc, func(t *testing.T) {
			f := newFixture(t)
			script(t, filepath.Join(f.bare, "hooks", "post-receive"), c.hook)
			gh := fakeGH(t)
			writeFile(t, filepath.Join(gh, "logged-in"), "")
			req := f.request(policy.ProxyPR, "origin")
			req.PATH = gh
			res := f.run(t, req)
			if !res.OK || !res.Pushed || res.PRURL != "" || res.WebURL != c.webURL || res.Message != c.message {
				t.Fatalf("result = %+v", res)
			}
			if got := ghCalls(t, gh); len(got) != 0 {
				t.Errorf("gh ran for a remote that is not GitHub: %q", got)
			}
		})
	}
}

func TestPRText(t *testing.T) {
	for _, c := range []struct{ command, title, body string }{
		{`gh pr create --title "a b" --body 'c'`, "a b", "c"},
		{`gh pr create --title=x --body=y`, "x", "y"},
		{`gh pr create -t x -b y`, "x", "y"},
		{`gh pr create -tx -by`, "x", "y"},
		{`gh pr create --title a --title b`, "b", ""},
		{`gh pr create --title -x --body --repo=evil/repo`, "-x", "--repo=evil/repo"},
		{`gh pr new -t n`, "n", ""},
		{`GH pr create -t up`, "up", ""},
		{`/opt/homebrew/bin/gh pr create -t abs`, "abs", ""},
		{`/bin/zsh -lc 'gh pr create --title "t" --body "b"'`, "t", "b"},
		{`bash -c "cd x && gh pr create -t \"t2\""`, "t2", ""},
		{`sh -c 'sh -c "gh pr create -t deep"'`, "deep", ""},
		{`git push origin x && gh pr create -t 'T' -b $'line1\nline2'`, "T", "line1\nline2"},
		{`gh pr create --title "$T" --body "$(cat f)"`, "", ""},
		{"gh pr create --title `id` --body x$HOME", "", ""},
		{`gh pr create --body-file notes.md -F x`, "", ""},
		{`gh pr create -- --title x`, "", ""},
		{`glab mr create --title T -d D`, "T", "D"},
		{`glab mr create -t T -b notbody`, "T", ""},
		{`gh pr view --title x`, "", ""},
		{`gh pr create --title "unclosed`, "", ""},
		{`echo gh pr create -t x`, "", ""},
	} {
		title, body := prText(c.command)
		if title != c.title || body != c.body {
			t.Errorf("prText(%q) = %q, %q; want %q, %q", c.command, title, body, c.title, c.body)
		}
	}
}

func TestGitHubRepo(t *testing.T) {
	for _, c := range []struct{ url, owner, name string }{
		{"https://github.com/o/r.git", "o", "r"},
		{"https://github.com/o/r", "o", "r"},
		{"https://github.com/o/r/", "o", "r"},
		{"https://x-access-token:synthetic@github.com/o/r.git", "o", "r"},
		{"http://GitHub.com/O-1/r.js.git", "O-1", "r.js"},
		{"git@github.com:o/r.git", "o", "r"},
		{"github.com:o/r", "o", "r"},
		{"ssh://git@github.com/o/r.git", "o", "r"},
		{"ssh://git@ssh.github.com:443/o/r.git", "o", "r"},
		{"git://github.com/o/r.git", "o", "r"},
		{"https://gitlab.com/o/r.git", "", ""},
		{"https://github.com.evil.example/o/r", "", ""},
		{"https://evil.example/github.com/o/r", "", ""},
		{"https://github.com/o/r/extra", "", ""},
		{"https://github.com/o/..", "", ""},
		{"/synthetic/remote.git", "", ""},
		{"", "", ""},
	} {
		owner, name, ok := githubRepo(c.url)
		if owner != c.owner || name != c.name || ok != (c.owner != "") {
			t.Errorf("githubRepo(%q) = %q, %q, %v", c.url, owner, name, ok)
		}
	}
	if got := compareURL("o", "r", "main", "ar/3/fix-login"); got != "https://github.com/o/r/compare/main...ar/3/fix-login?expand=1" {
		t.Errorf("compareURL = %q", got)
	}
}

func TestRedact(t *testing.T) {
	in := "fatal: unable to access 'https://user:ghp_synthetic@github.com/o/r.git/':\n\tThe requested URL returned error: 403\x1b[0m"
	if got, want := redact(in), "fatal: unable to access 'https://github.com/o/r.git/': The requested URL returned error: 403 [0m"; got != want {
		t.Errorf("redact = %q\nwant %q", got, want)
	}
	if got := redact(strings.Repeat("长", 400)); len([]rune(got)) != maxText+1 || !strings.HasSuffix(got, "…") {
		t.Errorf("long text: %d runes", len([]rune(got)))
	}
	if got := remoteLink("remote: \nremote: visit:   \nremote:   https://u:p@example.invalid/mr/new?x=1.   \n"); got != "https://example.invalid/mr/new?x=1" {
		t.Errorf("remoteLink = %q", got)
	}
}
