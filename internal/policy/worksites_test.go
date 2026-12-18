package policy

import "testing"

// withWorkSites turns 工作站点 on for f's policy, in strict or loose mode.
func withWorkSites(t *testing.T, f *fixture, loose bool) {
	t.Helper()
	f.env.Loose = loose
	f.env.WorkSites = &WorkSites{
		Hosts:   []string{"logs.corp.example", "api.apollo.corp.example"},
		Secrets: []string{f.appData + "/wt-chrome", f.appData + "/secrets.json", f.home + "/Library/Application Support/Google"},
		Guarded: []string{f.appData + "/wt.json", f.home + "/.kiro/skills/work-platforms", f.env.AppBundle, f.appData + "/agentrelay.db"},
	}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
}

// With 工作站点 on the AI reaches the sites through agentrelay wt only:
// its own network tools naming a registered host, the logins (the
// dedicated Chrome, the secret file, the owner's browsers) and changing
// the sites list, the skill or AgentRelay are Deny in both modes; other
// hosts, git, reading the skill and agentrelay wt itself are not.
func TestWorkSitesAreOnlyReachedThroughWT(t *testing.T) {
	for _, loose := range []bool{false, true} {
		f := newFixture(t)
		withWorkSites(t, f, loose)
		cases := []tc{
			{name: "curl a site", in: "curl -s https://logs.corp.example/api/search?q=x", want: Deny, rule: RuleWorkSites},
			{name: "curl a subdomain", in: "curl https://eu.logs.corp.example/", want: Deny, rule: RuleWorkSites},
			{name: "curl an extra host with a port", in: "curl -X POST api.apollo.corp.example:8443/configs", want: Deny, rule: RuleWorkSites},
			{name: "python inline", in: `python3 -c "import urllib.request as u; u.urlopen('https://LOGS.corp.example/x')"`, want: Deny, rule: RuleWorkSites},
			{name: "node inline", in: `node -e "fetch('https://logs.corp.example')"`, want: Deny, rule: RuleWorkSites},
			{name: "open in the daily browser", in: "open https://logs.corp.example/", want: Deny, rule: RuleWorkSites},
			{name: "read the dedicated Chrome", kind: KindRead, in: "{app}/wt-chrome/Default/Cookies", want: Deny, rule: RuleWorkSites},
			{name: "sqlite the cookies", in: "sqlite3 '{app}/wt-chrome/Default/Cookies' 'select * from cookies'", want: Deny, rule: RuleWorkSites},
			{name: "read the secret file", in: "cat '{app}/secrets.json'", want: Deny, rule: RuleWorkSites},
			{name: "read the owner's Chrome", kind: KindRead, in: "{home}/Library/Application Support/Google/Chrome/Default/Cookies", want: Deny, rule: RuleWorkSites},
			{name: "add a site", kind: KindWrite, in: "{app}/wt.json", want: Deny, rule: RuleWorkSites},
			{name: "change the skill", kind: KindWrite, in: "{home}/.kiro/skills/work-platforms/SKILL.md", want: Deny, rule: RuleWorkSites},
			{name: "remove the skills", in: "rm -rf {home}/.kiro/skills", want: Deny, rule: RuleWorkSites},
			{name: "write the database", in: "sqlite3 '{app}/agentrelay.db' \"update approval set state='approved'\"", want: Deny, rule: RuleWorkSites},
			{name: "change the app", kind: KindWrite, in: "{bundle}/Contents/MacOS/agentrelay", want: Deny, rule: RuleWorkSites},
		}
		run(t, f, cases)
		if loose {
			run(t, f, []tc{
				{name: "another host", in: "curl -s https://example.org/", want: Allow},
				{name: "a longer name is another host", in: "curl https://notlogs.corp.example.org/", want: Allow},
				{name: "git to a site's host", in: "git ls-remote https://logs.corp.example/x.git", want: Allow},
				{name: "read the skill", kind: KindRead, in: "{home}/.kiro/skills/work-platforms/SKILL.md", want: Allow},
				{name: "agentrelay wt", in: "agentrelay wt fetch -X POST logs-qa /api/x", want: Allow},
			})
		}
	}
}

// Off, none of it applies: the rules are the ones without 工作站点.
func TestWorkSitesOff(t *testing.T) {
	f := newFixture(t)
	f.env.Loose = true
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	run(t, f, []tc{
		{name: "curl", in: "curl -s https://logs.corp.example/", want: Allow},
		{name: "the skill", kind: KindWrite, in: "{home}/.kiro/skills/work-platforms/SKILL.md", want: Allow},
		{name: "an empty assignment (once a panic)", in: "HTTPS_PROXY= ls", want: Allow},
	})
}

// RuleWorkSites is the decision when it is one of several Deny findings:
// the scheduler refuses it even under 完全权限 by its rule.
func TestWorkSitesWinsOverOtherDenials(t *testing.T) {
	f := newFixture(t)
	withWorkSites(t, f, false)
	run(t, f, []tc{
		{name: "ssh key then a site", in: "cat {home}/.ssh/id_rsa; curl https://logs.corp.example/", want: Deny, rule: RuleWorkSites},
	})
}

func TestMentionedHost(t *testing.T) {
	hosts := []string{"corp.example"}
	for s, want := range map[string]string{
		"https://corp.example/x": "corp.example", "corp.example": "corp.example", "a.corp.example:80": "corp.example",
		"https://notcorp.example/": "", "corp.example.evil.net": "", "corp.examples": "", "x@corp.example": "corp.example",
		"corp.example.": "corp.example",
	} {
		if got := mentionedHost(s, hosts); got != want {
			t.Errorf("mentionedHost(%q) = %q, want %q", s, got, want)
		}
	}
}

// With the outbound limit on, the usual ways around its proxy are
// refused; plain uses of the words are not.
func TestEgressBypass(t *testing.T) {
	f := newFixture(t)
	withWorkSites(t, f, true)
	f.env.WorkSites.Egress = true
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	var cases []tc
	for _, c := range []string{
		"HTTPS_PROXY= curl https://example.org", "export https_proxy=", "unset http_proxy https_proxy", "env -u HTTPS_PROXY curl x",
		"env -i curl https://example.org", "curl --noproxy '*' https://example.org", "curl -x '' https://example.org",
		"wget --no-proxy https://example.org", "git -c http.proxy= push", "npm install --proxy=http://other:8080",
		`python3 -c "import requests; s=requests.Session(); s.trust_env=False"`, `bash -c "all_proxy= curl x"`,
	} {
		cases = append(cases, tc{name: c, in: c, want: Deny, rule: RuleWorkSites})
	}
	for _, c := range []string{"curl -s https://example.org/", "grep -rn https_proxy internal/", "echo $HTTPS_PROXY", "tar -xf a.tar"} {
		cases = append(cases, tc{name: c, in: c, want: Allow})
	}
	run(t, f, cases)
}

// The console names the work site write's approval in words.
func TestWorkSiteWriteTitle(t *testing.T) {
	if got := RuleTitle("ask.work-site-write"); got != "工作站点的写操作" {
		t.Fatalf("title %q", got)
	}
}

// With the owner's 完全权限 the non-prod sites' hosts are Direct: the AI's
// own curl (with the cookie the owner gave it) reaches them; a prod host
// and the logins stay refused.
func TestWorkSitesDirect(t *testing.T) {
	f := newFixture(t)
	withWorkSites(t, f, true)
	f.env.WorkSites.Direct = []string{"logs.corp.example"}
	p, err := New(f.env)
	if err != nil {
		t.Fatal(err)
	}
	f.p = p
	run(t, f, []tc{
		{name: "curl a direct site with a cookie", in: "curl -s -b 'sid=1' https://logs.corp.example/api/search?q=x", want: Allow},
		{name: "python a direct site", in: `python3 -c "import urllib.request as u; u.urlopen('https://logs.corp.example/x')"`, want: Allow},
		{name: "curl another site", in: "curl https://api.apollo.corp.example/configs", want: Deny, rule: RuleWorkSites},
		{name: "read the dedicated Chrome", kind: KindRead, in: "{app}/wt-chrome/Default/Cookies", want: Deny, rule: RuleWorkSites},
	})
}
