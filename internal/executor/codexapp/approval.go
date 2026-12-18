package codexapp

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// Approval request methods (generate-ts ServerRequest).
const (
	methodCommandApproval    = "item/commandExecution/requestApproval"
	methodFileChangeApproval = "item/fileChange/requestApproval"
	methodPermissions        = "item/permissions/requestApproval"
)

// outsideMessage is told to the model when the owner accepted a file change
// that writes outside the sandbox's writable range: approved actions stay
// in the sandbox (R6.2), so AgentRelay never hands such a patch to Codex.
const outsideMessage = "AgentRelay：这次改动涉及沙箱可写范围以外的文件，不能执行，已拒绝。跳过这一步，继续其余工作，并在结果里说明。"

const steerTimeout = 30 * time.Second

// approval is a pending approval request: received, not answered yet.
type approval struct {
	id       json.RawMessage // the server's JSON-RPC id
	method   string
	threadID string
	turnID   string
	itemID   string
	req      executor.ActionRequest
	// outside: a file change that writes outside the writable range.
	outside bool
	// perms is what a permissions request asks for, granted as is when
	// the run has 完全权限 and the scheduler accepted it.
	perms json.RawMessage

	ctx      context.Context
	cancel   context.CancelFunc
	resolved bool // the server withdrew the request (serverRequest/resolved)
}

// approvals is the run's waiting queue: requests are judged one at a time
// in arrival order, so while one waits for the owner every later one (sub
// agents included) stays unanswered and is judged after it is decided.
type approvals struct {
	mu      sync.Mutex
	queue   []*approval
	current *approval
	byID    map[string]*approval
	wake    chan struct{}
	closed  bool
}

func newApprovals() *approvals {
	return &approvals{byID: map[string]*approval{}, wake: make(chan struct{}, 1)}
}

// push queues a request; false once the run is ending.
func (q *approvals) push(a *approval) bool {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.queue = append(q.queue, a)
	q.byID[string(a.id)] = a
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
	return true
}

// next returns the next request to judge, or nil once closed and empty.
func (q *approvals) next() *approval {
	for {
		q.mu.Lock()
		if len(q.queue) > 0 {
			a := q.queue[0]
			q.queue = q.queue[1:]
			q.current = a
			q.mu.Unlock()
			return a
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return nil
		}
		<-q.wake
	}
}

func (q *approvals) done(a *approval) {
	q.mu.Lock()
	if q.current == a {
		q.current = nil
	}
	delete(q.byID, string(a.id))
	q.mu.Unlock()
	a.cancel()
}

// resolve marks a request the server withdrew: it is not judged (or its
// judge call is cancelled) and gets no reply.
func (q *approvals) resolve(id json.RawMessage) {
	q.mu.Lock()
	a := q.byID[string(id)]
	if a != nil {
		a.resolved = true
	}
	q.mu.Unlock()
	if a != nil {
		a.cancel()
	}
}

func (q *approvals) isResolved(a *approval) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return a.resolved
}

func (q *approvals) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// commandParams is item/commandExecution/requestApproval.
type commandParams struct {
	Kind           string          `json:"kind"`
	ThreadID       string          `json:"threadId"`
	TurnID         string          `json:"turnId"`
	ItemID         string          `json:"itemId"`
	ApprovalID     *string         `json:"approvalId"`
	Command        *string         `json:"command"`
	Cwd            *string         `json:"cwd"`
	CommandActions []commandAction `json:"commandActions"`
}

type commandAction struct {
	Type    string  `json:"type"`
	Command string  `json:"command"`
	Path    *string `json:"path"`
}

// fileChangeParams is item/fileChange/requestApproval. The paths are in
// the fileChange item of the same itemId, which item/started announces
// first.
type fileChangeParams struct {
	ThreadID  string  `json:"threadId"`
	TurnID    string  `json:"turnId"`
	ItemID    string  `json:"itemId"`
	GrantRoot *string `json:"grantRoot"`
}

// permissionsParams is item/permissions/requestApproval.
type permissionsParams struct {
	ThreadID    string `json:"threadId"`
	TurnID      string `json:"turnId"`
	ItemID      string `json:"itemId"`
	Cwd         string `json:"cwd"`
	Permissions struct {
		FileSystem *struct {
			Read  []string `json:"read"`
			Write []string `json:"write"`
		} `json:"fileSystem"`
		Network *struct {
			Enabled *bool `json:"enabled"`
		} `json:"network"`
	} `json:"permissions"`
}

// fileChange is one entry of a fileChange item's changes.
type fileChange struct {
	Path string `json:"path"`
	Kind struct {
		Type     string  `json:"type"`
		MovePath *string `json:"move_path"`
	} `json:"kind"`
}

func fingerprint(tool, input, cwd string) string {
	h := sha256.Sum256([]byte(tool + "\x00" + input + "\x00" + cwd))
	return hex.EncodeToString(h[:])
}

// commandAction turns a command approval into a policy action. writeStdin
// (input to a command already running) cannot be graded from its text.
func commandRequest(p commandParams, workspace string) executor.ActionRequest {
	cmd, cwd := deref(p.Command), deref(p.Cwd)
	if cwd == "" {
		cwd = workspace
	}
	a := policy.Action{Executor: "codex", Kind: policy.KindCommand, Command: cmd, Cwd: cwd}
	switch p.Kind {
	case "", "command", "humanCommand":
		for _, ca := range p.CommandActions {
			if p := deref(ca.Path); p != "" && ca.Type != "unknown" {
				a.Paths = append(a.Paths, p)
			}
		}
	case "writeStdin":
		a.Kind = policy.KindStdin
	default:
		a.Kind = policy.KindTool
		a.RawTool = "commandExecution/" + p.Kind
	}
	return executor.ActionRequest{Action: a, Fingerprint: fingerprint(methodCommandApproval+"/"+p.Kind, cmd, cwd), ItemID: p.ItemID}
}

// fileChangeRequest turns a file change approval into a write (or, when
// every change deletes, a delete) of the changed paths. Without the item's
// changes the paths are unknown and policy asks (ask.undecidable).
func fileChangeRequest(p fileChangeParams, changes []fileChange, workspace string) executor.ActionRequest {
	a := policy.Action{Executor: "codex", Kind: policy.KindWrite, Cwd: workspace, RawTool: "apply_patch"}
	deletes := 0
	for _, c := range changes {
		a.Paths = append(a.Paths, c.Path)
		if mp := deref(c.Kind.MovePath); mp != "" {
			a.Paths = append(a.Paths, mp)
		}
		if c.Kind.Type == "delete" {
			deletes++
		}
	}
	if gr := deref(p.GrantRoot); gr != "" {
		// A request to write under a new root for the rest of the session:
		// that widens the sandbox, which is never granted.
		a = policy.Action{Executor: "codex", Kind: policy.KindPermission, Cwd: workspace, Paths: []string{gr}, RawTool: "apply_patch.grantRoot"}
	} else if len(changes) > 0 && deletes == len(changes) {
		a.Kind = policy.KindDelete
	}
	sorted := append([]string(nil), a.Paths...)
	sort.Strings(sorted)
	req := executor.ActionRequest{Action: a, Fingerprint: fingerprint(methodFileChangeApproval, strings.Join(sorted, "\x00"), workspace), ItemID: p.ItemID}
	if a.Kind != policy.KindPermission {
		req.Changes = fileChanges(changes)
	}
	return req
}

// fileChanges maps fileChange kinds onto the round's file list: add,
// delete and update; an update with move_path deletes the old path and
// adds the new one.
func fileChanges(changes []fileChange) []executor.FileChange {
	var out []executor.FileChange
	for _, c := range changes {
		switch mp := deref(c.Kind.MovePath); {
		case c.Kind.Type == "add":
			out = append(out, executor.FileChange{Path: c.Path, Change: executor.ChangeAdded})
		case c.Kind.Type == "delete":
			out = append(out, executor.FileChange{Path: c.Path, Change: executor.ChangeDeleted})
		case mp != "":
			out = append(out, executor.FileChange{Path: c.Path, Change: executor.ChangeDeleted},
				executor.FileChange{Path: mp, Change: executor.ChangeAdded})
		default:
			out = append(out, executor.FileChange{Path: c.Path, Change: executor.ChangeModified})
		}
	}
	return out
}

// permissionsRequest is a request for more sandbox permissions; policy
// denies every one (deny.sandbox-bypass). Under 完全权限 the scheduler
// accepts it and the request is granted.
func permissionsRequest(p permissionsParams, raw json.RawMessage) executor.ActionRequest {
	a := policy.Action{Executor: "codex", Kind: policy.KindPermission, Cwd: p.Cwd, RawTool: "permissions"}
	if fs := p.Permissions.FileSystem; fs != nil {
		a.Paths = append(append(a.Paths, fs.Read...), fs.Write...)
	}
	var perms json.RawMessage
	var whole struct {
		Permissions json.RawMessage `json:"permissions"`
	}
	if json.Unmarshal(raw, &whole) == nil {
		perms = whole.Permissions
	}
	a.Command = string(perms)
	return executor.ActionRequest{Action: a, Fingerprint: fingerprint(methodPermissions, string(perms), p.Cwd), ItemID: p.ItemID}
}

// outsideWritable reports whether a file change writes a path the profile
// does not make writable. Relative paths are taken from the workspace.
func outsideWritable(entries []Entry, changes []fileChange, workspace string) bool {
	check := func(p string) bool {
		if !filepath.IsAbs(p) {
			p = filepath.Join(workspace, p)
		}
		return access(entries, filepath.Clean(p)) != Write
	}
	for _, c := range changes {
		if check(c.Path) {
			return true
		}
		if mp := deref(c.Kind.MovePath); mp != "" && check(mp) {
			return true
		}
	}
	return false
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}
