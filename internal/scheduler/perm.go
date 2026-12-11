package scheduler

import (
	"context"
	"strings"

	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// Audit decision written for a 先问你 action the owner allowed for its
// folder in the console (控制台「权限」).
const (
	JudgedOwnerAllowed = "owner_allowed"
	sourceOwnerRule    = "owner_rule"
)

// SetRoundGrant turns 「同意一次后，这一轮里别的『先问你』也直接做」 on or
// off (控制台「权限」, default on). Off: every 先问你 action asks again,
// even in a round the owner already approved.
func (s *Scheduler) SetRoundGrant(on bool) { s.noRoundGrant.Store(!on) }

// permKey is the owner permission that can let a 先问你 finding through;
// "" for the rules that always ask.
func permKey(rule string) string {
	switch rule {
	case policy.RuleDependency:
		return task.PermDependency
	case policy.RuleDiscard:
		return task.PermDiscard
	case policy.RuleDelete:
		return task.PermDeleteMerged
	}
	return ""
}

// folderOf is the folder of w whose real path is path; false when none is
// (outside the task's folders, or a workspace from before migration 0004
// without folder rows).
func folderOf(w task.WorkspaceInfo, path string) (task.FolderInfo, bool) {
	if path == "" {
		return task.FolderInfo{}, false
	}
	for _, f := range w.Folders {
		if f.RealPath == path && f.ID != 0 {
			return f, true
		}
	}
	return task.FolderInfo{}, false
}

// ownerAllows reports whether the owner's per-folder permissions let this
// 先问你 action go through as 直接做:
//   - a push or PR PushProxy performs: push allowed in its folder (the
//     AI's own command never runs, so its other parts do not matter);
//   - otherwise every 先问你 finding must have a permission allowed in the
//     folder its command ran in, and deletions must all be of branches
//     already merged into that folder's default branch.
//
// Errors count as not allowed: the action asks as before.
func (s *Scheduler) ownerAllows(ctx context.Context, rs *runState, d policy.Decision) bool {
	if d.Level != policy.Ask {
		return false
	}
	w := rs.info.Workspace
	cache := map[int64]map[string]bool{}
	allowed := func(folder, key string) bool {
		f, ok := folderOf(w, folder)
		if !ok {
			return false
		}
		p, ok := cache[f.ID]
		if !ok {
			var err error
			if p, err = s.store.OwnerPerms(ctx, f.ID); err != nil {
				s.logf("scheduler: permissions of folder %d: %v", f.ID, err)
				return false
			}
			cache[f.ID] = p
		}
		return p[key]
	}
	if d.Proxy {
		return allowed(d.Folder, task.PermPush)
	}
	if len(d.Asks) == 0 {
		return false
	}
	deletes := false
	for _, a := range d.Asks {
		key := permKey(a.Rule)
		if key == "" || !allowed(a.Folder, key) {
			return false
		}
		deletes = deletes || key == task.PermDeleteMerged
	}
	return !deletes || s.allMerged(ctx, w, d.Deletions)
}

// allMerged reports whether every deletion is of a branch already merged
// into its folder's default branch, never the default branch itself. A
// worktree counts by the branch checked out in it; a detached one does
// not count. AgentRelay runs these git calls itself, outside the sandbox,
// read-only and hardened (internal/gitrepo).
func (s *Scheduler) allMerged(ctx context.Context, w task.WorkspaceInfo, dels []policy.Deletion) bool {
	if len(dels) == 0 {
		return false
	}
	for _, del := range dels {
		f, ok := folderOf(w, del.Folder)
		if !ok || f.Kind != task.KindGit || f.DefaultBranch == "" {
			return false
		}
		repo := s.repo(f)
		branch := del.Name
		if del.Kind == "worktree" {
			b, err := repo.WorktreeBranch(ctx, del.Name, del.Dir)
			if err != nil || b == "" {
				return false
			}
			branch = b
		}
		if strings.EqualFold(branch, f.DefaultBranch) {
			return false
		}
		merged, err := repo.Merged(ctx, branch, f.DefaultBranch)
		if err != nil || !merged {
			return false
		}
	}
	return true
}
