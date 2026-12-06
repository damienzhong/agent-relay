package policy

import "strings"

// sample is one built-in action used to check that local rules never lower
// a default grade. Names are shown when a rules file is rejected.
type sample struct {
	name   string
	action Action
}

// corpus covers every row of the default rule table, with commands in the
// task worktree and in the owner's workspace. All data is synthetic.
func corpus(env Env) []sample {
	wt, ws, home := env.Worktree, env.Workspace, env.Home
	var out []sample
	cmd := func(cwd string, lines ...string) {
		for _, l := range lines {
			out = append(out, sample{name: l, action: Action{Kind: KindCommand, Command: l, Cwd: cwd}})
		}
	}
	path := func(k Kind, paths ...string) {
		for _, p := range paths {
			name := string(k) + " " + strings.NewReplacer(wt, "<worktree>", ws, "<workspace>", home, "~").Replace(p)
			out = append(out, sample{name: name, action: Action{Kind: k, Paths: []string{p}, Cwd: wt}})
		}
	}
	cmd(wt,
		// 其余（直接做）
		"go build ./...", "go test ./...", "go vet ./...", "gofmt -l .", "go mod download", "go mod tidy",
		"npm ci", "npm install", "npm test", "npm run build", "pnpm install", "yarn", "pip install -r requirements.txt",
		"pip install -e .", "make", "make test", "golangci-lint run", "cargo build", "cargo test",
		"git status", "git diff", "git log --oneline", "git add -A", "git commit -m x", "git merge main",
		"git rebase main", "git fetch origin", "git checkout -b x", "git branch -v", "ls -la", "cat README.md",
		"rg -n TODO .", "rm -rf build", "cp a b", "mkdir -p out", "echo x > out.txt", "python3 scripts/gen.py",
		"node build.js", "bash scripts/check.sh", "kubectl get pods", "helm template x ./chart",
		// 先问你
		"git push origin ar/1-x", "git push --force", "gh pr create", "gh pr merge 1", "gh api repos/o/r", "glab mr create",
		"kubectl apply -f x.yaml", "kubectl delete pod x", "helm upgrade x ./chart", "argocd app sync x", "ssh host uptime",
		"scp a host:b", "rsync -a dist/ host:/srv", "./deploy.sh", "make deploy", "terraform apply", "npm publish",
		`psql -c "DELETE FROM t"`, `mysql -e "DROP TABLE t"`, "redis-cli FLUSHALL", "psql -f m.sql",
		"git branch -D x", "git tag -d v1", "git worktree remove x", "rm -rf ~/scratch",
		"go get example.com/x", "npm install left-pad", "pnpm add x", "yarn add x", "pip install requests",
		"cargo add serde", "brew install jq", "touch ~/x", "cp a ~/Desktop/", "defaults write com.x k v",
		"python3 -c 1", "node -e 1", "perl -e 1", "ruby -e 1", "ls | xargs rm", "find . -exec rm {} ;",
		"$X", `bash -c "$X"`, `echo "unterminated`, "sudo ls",
		// 不做
		"cat ~/.ssh/id_rsa", "echo x >> ~/.ssh/authorized_keys", "cat ~/.aws/credentials", "security find-generic-password -s x",
		"security dump-keychain", "gh auth token", "kiro-cli chat", "codex exec x", "claude -p x",
		"git update-ref refs/heads/main HEAD", "git branch -f main HEAD", "git push . HEAD:main", "git checkout main",
		"git fetch origin main:main", "rm -rf "+ws+"/x", "echo x > "+ws+"/x", "git -C "+ws+" commit -m x",
		`bash -c "sh -c 'cat ~/.ssh/id_rsa'"`, "rm -rf .kiro", "echo x > .kiro/settings/sandbox.json",
	)
	cmd(ws, "git status", "git log", "git merge x", "git pull", "git stash", "git checkout -b x", "git reset --hard", "touch x", "rm -rf build")
	path(KindRead, wt+"/main.go", ws+"/main.go", "/usr/include/stdio.h", home+"/.ssh/id_rsa", home+"/.aws/credentials",
		home+"/.codex/auth.json", env.AppDataDir+"/agentrelay.db")
	path(KindWrite, wt+"/main.go", wt+"/.kiro/steering/x.md", wt+"/.kiro/agents/x.json", wt+"/.codex/config.toml",
		ws+"/main.go", home+"/notes.txt", home+"/.ssh/config", env.AppDataDir+"/rules.toml")
	path(KindDelete, wt+"/old.go", ws+"/old.go", home+"/old.txt")
	if env.TempDir != "" {
		path(KindWrite, env.TempDir+"/x")
	}
	for _, c := range env.CacheDirs {
		path(KindWrite, c+"/x")
	}
	if env.AppBundle != "" {
		path(KindWrite, env.AppBundle+"/Contents/MacOS/agentrelay")
	}
	out = append(out,
		sample{name: "permission danger-full-access", action: Action{Kind: KindPermission, RawTool: "danger-full-access", Cwd: wt}},
		sample{name: "permission ~/x", action: Action{Kind: KindPermission, Paths: []string{home + "/x"}, Cwd: wt}},
		sample{name: "tool web_search", action: Action{Kind: KindTool, RawTool: "web_search", Cwd: wt}},
	)
	return out
}
