package scheduler

import (
	"regexp"
	"strings"

	"agentrelay/internal/policy"
)

// otherProgram is the audit target of a program outside the known list
// (design「审计」): an AI's own script is a file name, and audit records no
// file names. The approval card, sent to the owner's private chat, still
// shows the program's name.
const otherProgram = "其他程序"

// auditTarget redacts a Policy target for audit_event. A target is a path
// category ("workspace", "credential:ssh"), a fixed word of Policy
// ("dynamic-program", "tool:<name>") or a command: the program, maybe its
// subcommand words, maybe ": <category>" for a path it touched. When its
// first word is neither a known program nor one of Policy's fixed words,
// that word is written as 其他程序; what follows it is Policy's own
// vocabulary (an unknown program gets no subcommand words).
func auditTarget(target string) string {
	if target == "" {
		return ""
	}
	i := strings.IndexAny(target, " :")
	head, rest := target, ""
	if i >= 0 {
		head, rest = target[:i], target[i:]
	}
	if knownWord(head) {
		return target
	}
	return otherProgram + rest
}

// auditSummary is describe(d) with the target redacted: the target of
// approval_requested.
func auditSummary(d policy.Decision) string {
	if d.Target == "" {
		return policy.RuleTitle(d.Rule)
	}
	return policy.RuleTitle(d.Rule) + "（" + auditTarget(d.Target) + "）"
}

var pythonName = regexp.MustCompile(`^(python|pypy)[0-9.]*$`)

func knownWord(w string) bool {
	return knownWords[w] || pythonName.MatchString(w)
}

// knownWords are the first words of audit targets that name no file: the
// programs Policy has rules for, common development and system tools, and
// Policy's path categories and fixed words. The list only decides what
// audit writes; Policy itself is unchanged.
var knownWords = setOf(`
	cwd inbox cache tmp dev outside workspace workspace-config other-workspace credential agentrelay tool kind
	empty-command nesting-too-deep command-too-long unparsed redirect dynamic-program deploy-script stdin no-path permission
	bash sh zsh dash ksh mksh fish
	kiro-cli kiro codex claude claude-code gemini gemini-cli cursor-agent opencode opencode-ai aider amp goose
	grep egrep fgrep rg ag ack echo printf cat less more head tail wc sort uniq cut tr sed gsed awk gawk mawk nawk jq yq
	diff cmp find fd bat sd xargs
	cd pushd popd eval trap source . env sudo doas command builtin exec nohup nice time timeout caffeinate stdbuf
	git gh glab node nodejs bun deno perl ruby php lua luajit rscript r osascript open parallel pwsh powershell expect
	rm unlink rmdir srm shred trash mv cp ln install ditto gcp touch mkdir mkfifo tee truncate chmod chown chgrp chflags dd
	curl wget security launchctl defaults crontab diskutil dscl networksetup systemsetup pmset nvram csrutil spctl tccutil
	scutil chsh passwd mount umount profiles kextload su ssh-keygen ssh-add ssh-copy-id ssh scp sftp mosh sshpass autossh rsync
	kubectl oc kubecolor k3s microk8s helm argocd terraform tofu pulumi cdk sam serverless sls fly flyctl netlify firebase
	wrangler eas goreleaser twine vercel heroku aws gsutil rclone gcloud az doctl ansible ansible-playbook fastlane kamal cap
	skaffold xcrun docker podman psql mysql mariadb clickhouse-client cqlsh sqlcmd sqlite3 duckdb redis-cli mongosh mongo
	go gofmt goimports golangci-lint staticcheck npm pnpm yarn npx bunx pnpx uvx pipx pip pip3 uv poetry pdm pipenv conda mamba
	micromamba cargo rustc rustfmt brew gem bundle composer mint apt apt-get yum dnf apk port swift swiftc dotnet pod
	make gmake just task rake mage cmake ninja bazel gradle mvn java javac kotlin kotlinc tsc eslint prettier jest vitest
	mocha pytest mypy ruff black flake8 pylint tox clang gcc cc xcodebuild
	ls pwd which whoami date uname stat file test true false sleep basename dirname realpath readlink id hostname
	tar zip unzip gzip gunzip xz base64 shasum sha256sum md5 openssl ps kill lsof du df sysctl ping dig nslookup plutil
	codesign hdiutil mdfind pbcopy pbpaste sips
`)

func setOf(s string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(s) {
		m[w] = true
	}
	return m
}
