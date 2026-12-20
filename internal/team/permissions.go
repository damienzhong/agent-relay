package team

import (
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"agentrelay/internal/policy"
)

// Permissions intersects the ordinary strict policy with one member's
// filesystem scope. Only inputs staged for this member and their own output
// are visible. This preflight never grants shell, tool or approval privileges.
// Enforcement also requires an executor sandbox at dispatch (not part of
// team configuration). No ordinary task inherits these settings.
type Permissions struct {
	base          *policy.Policy
	input, output string
}

// Permissions requires an isolated run directory, never the project itself.
// Each member's working directory is <run>/<member ID>/<role area>.
func (m Member) Permissions(env policy.Env) (*Permissions, error) {
	area := WriteArea(m.Role)
	if m.ID <= 0 || area == "" || env.Loose || len(env.MoreFolders) != 0 || !filepath.IsAbs(env.Workspace) || env.Workspace == "/" {
		return nil, errors.New("team: invalid member workspace or permission mode")
	}
	dir := filepath.Join(env.Workspace, strconv.FormatInt(m.ID, 10))
	p := &Permissions{input: filepath.Join(dir, "inputs"), output: filepath.Join(dir, area)}
	for _, path := range []string{p.input, p.output} {
		real, err := filepath.EvalSymlinks(path)
		if err != nil || real != path {
			return nil, errors.New("team: missing or redirected workspace")
		}
		if fi, err := os.Stat(path); err != nil || !fi.IsDir() {
			return nil, errors.New("team: invalid workspace")
		}
	}
	env.Workspace = p.output
	env.Inbox = p.input
	base, err := policy.New(env)
	if err != nil {
		return nil, err
	}
	p.base = base
	return p, nil
}

func (p *Permissions) Decide(a policy.Action) policy.Decision {
	deny := policy.Decision{Level: policy.Deny, Rule: "deny.team-scope", Target: "team"}
	if p == nil || p.base == nil || (a.Kind != policy.KindRead && a.Kind != policy.KindWrite) || len(a.Paths) == 0 || a.Command != "" || a.RawTool != "" {
		return deny
	}
	if a.Cwd != "" && a.Cwd != p.output {
		return deny
	}
	for _, path := range a.Paths {
		if path == "" || strings.HasPrefix(path, "~") || filepath.Clean(path) != path {
			return deny
		}
		if !filepath.IsAbs(path) {
			path = filepath.Join(p.output, path)
		}
		if !within(p.output, path, a.Kind == policy.KindWrite) && !(a.Kind == policy.KindRead && within(p.input, path, false)) {
			return deny
		}
	}
	d := p.base.Decide(a)
	if d.Level != policy.Allow {
		return deny
	}
	return d
}

// Reject existing links anywhere on the route, including a dangling link
// or a hard link to another member's file. A write may create a new leaf.
func within(root, path string, write bool) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil || !filepath.IsLocal(rel) || rel == "." {
		return false
	}
	parent, err := filepath.EvalSymlinks(filepath.Dir(path))
	if err != nil || parent != filepath.Dir(path) {
		return false
	}
	fi, err := os.Lstat(path)
	if err != nil {
		return write && os.IsNotExist(err)
	}
	if fi.IsDir() {
		return !write
	}
	if !fi.Mode().IsRegular() {
		return false
	}
	info, ok := fi.Sys().(*syscall.Stat_t)
	return ok && info.Nlink == 1
}
