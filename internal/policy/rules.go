package policy

import (
	"bytes"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/BurntSushi/toml"
)

// Local rules come from ~/Library/Application Support/AgentRelay/rules.toml.
// They can only make the grading stricter:
//
//	[[rule]]
//	id      = "local.ask-go-test"   # required, unique, "local." prefix
//	level   = "ask"                 # "ask" or "deny" ("allow" is rejected by the check below)
//	program = "go"                  # program name after wrappers (sudo, env, ...) are stripped
//	args    = ["test"]              # optional: leading positional arguments
//
//	[[rule]]
//	id     = "local.deny-secrets"
//	level  = "deny"
//	path   = "~/secrets/**"         # absolute or ~/; "/**" = the directory and everything below
//	access = ["read", "write"]      # optional: read, write, delete (default all)
type localRule struct {
	ID      string
	Level   Level
	Program string
	Args    []string
	Path    root // forms of the rule path; glob patterns are kept as-is
	Glob    bool
	Access  map[string]bool
}

type rulesFile struct {
	Rule []struct {
		ID      string   `toml:"id"`
		Level   string   `toml:"level"`
		Program string   `toml:"program"`
		Args    []string `toml:"args"`
		Path    string   `toml:"path"`
		Access  []string `toml:"access"`
	} `toml:"rule"`
}

var localID = regexp.MustCompile(`^local\.[a-z0-9][a-z0-9._-]{0,63}$`)

// LoosenError reports a local rule that would lower the default grade of a
// built-in sample action; the whole file is rejected.
type LoosenError struct {
	Rule    string // local rule ID
	Sample  string // the built-in sample it lowers
	Default Level
	Local   Level
}

func (e *LoosenError) Error() string {
	return fmt.Sprintf("policy: rules.toml rejected: rule %q lowers %q from %v to %v; local rules can only make grading stricter",
		e.Rule, e.Sample, e.Default, e.Local)
}

// WithLocalRules returns a copy of p that also applies the rules in data
// (the contents of rules.toml). The file is rejected as a whole if it does
// not parse or if any rule lowers the grade of any built-in sample action
// compared to the default rules.
func (p *Policy) WithLocalRules(data []byte) (*Policy, error) {
	rules, err := p.parseRules(data)
	if err != nil {
		return nil, err
	}
	q := *p
	q.local = rules
	for _, s := range corpus(p.env) {
		e := q.newEval(s.action.Cwd)
		e.decide(s.action)
		if len(e.loosened) > 0 {
			v := e.loosened[0]
			return nil, &LoosenError{Rule: v.rule, Sample: s.name, Default: v.def, Local: v.local}
		}
	}
	return &q, nil
}

func (p *Policy) parseRules(data []byte) ([]localRule, error) {
	var f rulesFile
	md, err := toml.NewDecoder(bytes.NewReader(data)).Decode(&f)
	if err != nil {
		return nil, fmt.Errorf("policy: rules.toml: %w", err)
	}
	if und := md.Undecoded(); len(und) > 0 {
		return nil, fmt.Errorf("policy: rules.toml: unknown key %q", und[0].String())
	}
	seen := map[string]bool{}
	var out []localRule
	for i, r := range f.Rule {
		where := fmt.Sprintf("policy: rules.toml rule %d", i+1)
		if !localID.MatchString(r.ID) {
			return nil, fmt.Errorf("%s: id %q must look like local.name (lowercase, digits, . _ -)", where, r.ID)
		}
		if seen[r.ID] {
			return nil, fmt.Errorf("%s: duplicate id %q", where, r.ID)
		}
		seen[r.ID] = true
		lvl, err := ParseLevel(r.Level)
		if err != nil {
			return nil, fmt.Errorf("%s (%s): %w", where, r.ID, err)
		}
		lr := localRule{ID: r.ID, Level: lvl, Program: r.Program, Args: r.Args}
		switch {
		case r.Program != "" && r.Path != "":
			return nil, fmt.Errorf("%s (%s): use either program or path, not both", where, r.ID)
		case r.Program != "":
			if len(r.Access) > 0 {
				return nil, fmt.Errorf("%s (%s): access only applies to path rules", where, r.ID)
			}
			if strings.Contains(r.Program, "/") {
				return nil, fmt.Errorf("%s (%s): program is a name, not a path", where, r.ID)
			}
		case r.Path != "":
			if len(r.Args) > 0 {
				return nil, fmt.Errorf("%s (%s): args only apply to program rules", where, r.ID)
			}
			abs, ok := p.expand(r.Path, "")
			if !ok || !filepath.IsAbs(abs) {
				return nil, fmt.Errorf("%s (%s): path must be absolute or start with ~/", where, r.ID)
			}
			abs = filepath.Clean(abs)
			if base, ok := strings.CutSuffix(abs, "/**"); ok {
				abs = base
			}
			lr.Glob = strings.ContainsAny(abs, "*?[")
			if lr.Glob {
				lr.Path = root{name: r.ID, forms: []string{abs}}
			} else {
				lr.Path = newRoot(r.ID, abs)
			}
			lr.Access = map[string]bool{}
			for _, a := range r.Access {
				if a != "read" && a != "write" && a != "delete" {
					return nil, fmt.Errorf("%s (%s): unknown access %q (want read, write, delete)", where, r.ID, a)
				}
				lr.Access[a] = true
			}
		default:
			return nil, fmt.Errorf("%s (%s): needs program or path", where, r.ID)
		}
		out = append(out, lr)
	}
	return out, nil
}

func accessName(acc access) string {
	switch acc {
	case accRead:
		return "read"
	case accDelete, accDeleteTree:
		return "delete"
	}
	return "write"
}

func (r localRule) matchPath(forms []string, acc access) bool {
	if r.Path.forms == nil || (len(r.Access) > 0 && !r.Access[accessName(acc)]) {
		return false
	}
	for _, f := range forms {
		if r.Glob {
			if ok, _ := filepath.Match(r.Path.forms[0], f); ok {
				return true
			}
		} else if r.Path.contains(f) {
			return true
		}
	}
	return false
}

func (r localRule) matchProgram(prog string, positional []string) bool {
	if r.Program == "" || r.Program != prog || len(r.Args) > len(positional) {
		return false
	}
	for i, a := range r.Args {
		if positional[i] != a {
			return false
		}
	}
	return true
}
