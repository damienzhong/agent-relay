package policy

import "strings"

// parsed splits a command's arguments into options and positionals.
type parsed struct {
	pos      []arg
	opts     []string // option tokens as written; "--name" for "--name=value"
	vals     map[string][]arg
	dashdash bool
}

// parseArgs parses args; valued lists option names (space separated) that
// take the next word as their value. "-oVALUE" is understood for short ones.
func parseArgs(args []arg, valued string) parsed {
	vs := strings.Fields(valued)
	p := parsed{vals: map[string][]arg{}}
	for i := 0; i < len(args); i++ {
		a := args[i]
		if p.dashdash || !a.lit || a.s == "-" || !strings.HasPrefix(a.s, "-") {
			p.pos = append(p.pos, a)
			continue
		}
		if a.s == "--" {
			p.dashdash = true
			continue
		}
		if strings.HasPrefix(a.s, "--") {
			if k, v, ok := strings.Cut(a.s, "="); ok {
				p.opts = append(p.opts, k)
				p.vals[k] = append(p.vals[k], arg{s: v, lit: true})
				continue
			}
		}
		p.opts = append(p.opts, a.s)
		if contains(vs, a.s) {
			if i+1 < len(args) {
				p.vals[a.s] = append(p.vals[a.s], args[i+1])
				i++
			}
			continue
		}
		if !strings.HasPrefix(a.s, "--") && len(a.s) > 2 && contains(vs, a.s[:2]) {
			p.vals[a.s[:2]] = append(p.vals[a.s[:2]], arg{s: a.s[2:], lit: true})
		}
	}
	return p
}

// has reports whether any of the exact option names was given.
func (p parsed) has(names ...string) bool {
	for _, o := range p.opts {
		if contains(names, o) {
			return true
		}
	}
	return false
}

// short reports whether a single-dash option cluster contains c (-rf, -Rv).
func (p parsed) short(c byte) bool {
	for _, o := range p.opts {
		if !strings.HasPrefix(o, "--") && strings.IndexByte(o[1:], c) >= 0 {
			return true
		}
	}
	return false
}

// val returns all values given for any of the option names.
func (p parsed) val(names ...string) []arg {
	var out []arg
	for _, n := range names {
		out = append(out, p.vals[n]...)
	}
	return out
}

// word returns positional i as a literal, or "" with ok=false.
func (p parsed) word(i int) (string, bool) {
	if i >= len(p.pos) || !p.pos[i].lit {
		return "", false
	}
	return p.pos[i].s, true
}

func set(words string) map[string]bool {
	m := map[string]bool{}
	for _, w := range strings.Fields(words) {
		m[w] = true
	}
	return m
}
