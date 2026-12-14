package scheduler

import (
	"context"
	"net/url"
	"os/exec"
	"strings"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/netproxy"
	"agentrelay/internal/task"
)

// EgressRun is what the outbound limit of one run needs.
type EgressRun struct {
	Task, Run int64
	// Upstream is how the run would have gone out without the limit (the
	// system proxy, none while it is down and the run is on the stand-in
	// model).
	Upstream netproxy.Settings
	// Hosts are the hosts of the workspace's own git remotes (https and
	// http ones), which the task may fetch from and push to.
	Hosts []string
}

// egress puts the run behind the outbound limit when it is on (its proxy
// variables point at the limit's proxy). ok is false when the limit is on
// but could not start: the run must not start without it.
func (s *Scheduler) egress(ctx context.Context, rs *runState, req *executor.Request) (stop func(), ok bool) {
	if s.cfg.Egress == nil {
		return nil, true
	}
	r := EgressRun{Task: rs.info.Task.Number, Run: rs.id, Upstream: req.Env.Proxy, Hosts: s.remoteHosts(ctx, rs.info.Workspace)}
	set, stop, on, err := s.cfg.Egress(ctx, r)
	switch {
	case err != nil:
		s.logf("scheduler: outbound limit of #%d: %v", r.Task, err)
		return nil, false
	case !on:
		return nil, true
	}
	req.Env.Proxy = set
	return stop, true
}

// remoteHosts are the hosts of the http(s) remotes of the workspace's git
// folders.
func (s *Scheduler) remoteHosts(ctx context.Context, w task.WorkspaceInfo) []string {
	git := s.cfg.Git
	if git == "" {
		git = "git"
	}
	seen := map[string]bool{}
	var out []string
	for _, f := range w.Folders {
		if f.Kind != task.KindGit {
			continue
		}
		cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		b, err := exec.CommandContext(cctx, git, "-C", f.RealPath, "remote", "-v").Output()
		cancel()
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(b), "\n") {
			fs := strings.Fields(line)
			if len(fs) < 2 {
				continue
			}
			u, err := url.Parse(fs[1])
			if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" {
				continue
			}
			if h := strings.ToLower(u.Hostname()); !seen[h] {
				seen[h] = true
				out = append(out, h)
			}
		}
	}
	return out
}
