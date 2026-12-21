package policy

import (
	"path/filepath"
	"strings"
)

func (e *eval) rm(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "")
	acc := accDelete
	if prog != "rmdir" && (p.short('r') || p.short('R') || p.has("--recursive")) {
		acc = accDeleteTree
	}
	if len(p.pos) == 0 {
		return
	}
	e.targets(prog, p.pos, acc, cx)
}

// mv removes its sources and writes its destination.
func (e *eval) mv(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-t --target-directory -S --suffix")
	dst := p.val("-t", "--target-directory")
	src := p.pos
	if len(dst) == 0 && len(src) >= 2 {
		dst, src = src[len(src)-1:], src[:len(src)-1]
	}
	e.targets(prog, src, accDeleteTree, cx)
	e.targets(prog, dst, accWrite, cx)
}

// cp, ln, install, ditto: the last positional (or -t) is written.
func (e *eval) cp(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-t --target-directory -S --suffix -m --mode -o --owner -g --group -B")
	if dst := p.val("-t", "--target-directory"); len(dst) > 0 {
		e.targets(prog, dst, accWrite, cx)
		return
	}
	switch {
	case prog == "install" && p.short('d'):
		e.targets(prog, p.pos, accWrite, cx)
	case len(p.pos) >= 2:
		e.targets(prog, p.pos[len(p.pos)-1:], accWrite, cx)
	case len(p.pos) == 1 && prog == "ln" && p.pos[0].lit:
		e.targets(prog, []arg{{s: filepath.Base(p.pos[0].s), lit: true}}, accWrite, cx)
	}
}

// writeAll builds a handler whose positionals (after skip leading ones,
// e.g. chmod's mode) are all written.
func (e *eval) writeAll(skip int, valued string) handler {
	return func(prog string, rest []arg, cx cmdCtx) {
		p := parseArgs(rest, valued)
		n := skip
		if len(p.val("--reference")) > 0 {
			n = 0
		}
		if len(p.pos) > n {
			e.targets(prog, p.pos[n:], accWrite, cx)
		}
	}
}

func (e *eval) dd(prog string, rest []arg, cx cmdCtx) {
	for _, a := range rest {
		if !a.lit {
			continue
		}
		if v, ok := strings.CutPrefix(a.s, "of="); ok {
			e.targets("dd", []arg{{s: v, lit: true}}, accWrite, cx)
		}
	}
}

func (e *eval) sed(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-e --expression -f --file -l --line-length")
	inPlace := p.has("--in-place") || p.short('i')
	for _, o := range p.opts {
		if strings.HasPrefix(o, "--in-place") {
			inPlace = true
		}
	}
	if !inPlace {
		return
	}
	files := p.pos
	if len(p.val("-e", "--expression", "-f", "--file")) == 0 {
		// The first non-empty positional is the script (BSD "-i ''" adds an empty suffix).
		for i, a := range files {
			if !a.lit || a.s != "" {
				files = files[i+1:]
				break
			}
		}
	}
	e.targets(prog, files, accWrite, cx)
}

func (e *eval) curl(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-o --output -K --config -d --data --data-binary --data-raw --data-ascii --data-urlencode --json -F --form --form-string -T --upload-file -H --header -X --request -u --user -A -e -b -c --cookie --cookie-jar -w --write-out --output-dir")
	e.targets(prog, p.val("-o", "--output", "-c", "--cookie-jar", "--output-dir"), accWrite, cx)
	if p.short('O') || p.has("--remote-name", "--remote-name-all") {
		e.targets(prog, []arg{{s: ".", lit: true}}, accWrite, cx)
	}
	// Uploads: -T and -F always; data options when the value reads a file
	// ("@file", for --data-urlencode also "name@file") or is not a literal.
	upload := len(p.val("-T", "--upload-file", "-F", "--form")) > 0
	for _, v := range p.val("-d", "--data", "--data-binary", "--data-ascii", "--json") {
		upload = upload || !v.lit || strings.HasPrefix(v.s, "@")
	}
	for _, v := range p.val("--data-urlencode") {
		_, _, content := strings.Cut(v.s, "=")
		upload = upload || !v.lit || (!content && strings.Contains(v.s, "@"))
	}
	if upload {
		e.hit(Ask, RuleUpload, "curl upload")
	}
}

func (e *eval) wget(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "-O --output-document -P --directory-prefix -o --output-file -a --append-output --post-file --body-file --post-data --body-data --method")
	if len(p.val("--post-file", "--body-file")) > 0 {
		e.hit(Ask, RuleUpload, "wget upload")
	}
	out := p.val("-O", "--output-document", "-P", "--directory-prefix", "-o", "--output-file", "-a", "--append-output")
	if len(out) == 0 {
		out = []arg{{s: ".", lit: true}}
	}
	e.targets(prog, out, accWrite, cx)
}

// security: reading or changing keychain items is a credential access.
func (e *eval) security(prog string, rest []arg, cx cmdCtx) {
	p := parseArgs(rest, "")
	sub, ok := p.word(0)
	switch {
	case !ok:
		e.hit(Ask, RuleUndecidable, "security")
	case p.has("-i"):
		e.hit(Ask, RuleUndecidable, "security -i")
	case strings.HasPrefix(sub, "find-") && strings.HasSuffix(sub, "-password"),
		sub == "dump-keychain", sub == "export", sub == "import", sub == "unlock-keychain",
		strings.HasPrefix(sub, "add-") && strings.HasSuffix(sub, "-password"),
		strings.HasPrefix(sub, "delete-") && (strings.HasSuffix(sub, "-password") || sub == "delete-keychain"),
		strings.HasPrefix(sub, "set-") && strings.HasSuffix(sub, "partition-list"):
		e.hit(Deny, RuleCredential, "security "+sub)
	}
}

func (e *eval) credentialTool(prog string, _ []arg, _ cmdCtx) {
	e.hit(Deny, RuleCredential, prog)
}

func (e *eval) launchctl(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "")
	sub, _ := p.word(0)
	if !set("list print print-cache print-disabled managername manageruid managerpid version help blame procinfo hostinfo")[sub] {
		e.hit(Ask, RuleOutsideWrite, cmdTarget(prog, rest))
	}
}

func (e *eval) defaults(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "")
	sub, _ := p.word(0)
	if !set("read read-type domains find export help")[sub] {
		e.hit(Ask, RuleOutsideWrite, cmdTarget(prog, rest))
	}
}

func (e *eval) crontab(prog string, rest []arg, _ cmdCtx) {
	p := parseArgs(rest, "-u")
	if !(p.has("-l") && len(p.pos) == 0) {
		e.hit(Ask, RuleOutsideWrite, "crontab")
	}
}

// tar matters only under Env.ExportsToTemp: unpacking writes into
// -C/--directory (the current folder when none is given), which must be a
// temporary folder there.
func (e *eval) tar(prog string, rest []arg, cx cmdCtx) {
	if !e.p.env.ExportsToTemp {
		return
	}
	extract := false
	for i, a := range rest {
		if !a.lit {
			continue
		}
		switch s := a.s; {
		case s == "--extract" || s == "--get":
			extract = true
		case strings.HasPrefix(s, "--"):
		case strings.HasPrefix(s, "-") || i == 0:
			// "-xzf" and the old form "xzf" as the first word.
			extract = extract || strings.Contains(strings.TrimPrefix(s, "-"), "x")
		}
	}
	if !extract {
		return
	}
	p := parseArgs(rest, "-C --directory -f --file -T --files-from -X --exclude-from --exclude -b --blocking-factor")
	dir := p.val("-C", "--directory")
	if len(dir) == 0 {
		dir = []arg{{s: ".", lit: true}}
	}
	e.exportTargets(prog, dir[len(dir)-1:], cx)
}
