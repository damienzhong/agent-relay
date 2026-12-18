package codexapp

import (
	"context"
	"encoding/json"

	"agentrelay/internal/executor"
)

// onRequest handles a server request on the reader goroutine. Approval
// requests join the waiting queue; every other request is answered at once
// (a JSON-RPC error, or cancel for MCP elicitations), so none of them can
// hold the turn.
func (r *run) onRequest(c *conn, m message) {
	r.mu.Lock()
	started := r.started
	r.mu.Unlock()
	switch m.Method {
	case methodCommandApproval, methodFileChangeApproval, methodPermissions:
		if !started {
			_ = c.replyError(m.ID, -32603, "AgentRelay has not started the turn")
			return
		}
		a, err := r.newApproval(m)
		if err != nil {
			_ = c.replyError(m.ID, -32602, "AgentRelay cannot read this approval request")
			return
		}
		if !r.q.push(a) {
			// The run is ending: answer at once, like the waiting queue.
			a.cancel()
			r.answer(a, executor.Judgement{Verdict: executor.Cancel})
		}
	case "mcpServer/elicitation/request":
		// MCP servers are all off; an elicitation cannot be answered.
		r.e.logf("codexapp: cancelled %s", m.Method)
		_ = c.reply(m.ID, map[string]any{"action": "cancel", "content": nil, "_meta": nil})
	default:
		// item/tool/requestUserInput, item/tool/call, account/chatgptAuthTokens/refresh,
		// attestation/generate, the legacy applyPatchApproval and execCommandApproval,
		// and anything newer.
		r.e.logf("codexapp: refused %s", m.Method)
		_ = c.replyError(m.ID, -32601, "AgentRelay does not handle "+m.Method)
	}
}

func (r *run) newApproval(m message) (*approval, error) {
	a := &approval{id: canonID(m.ID), method: m.Method}
	switch m.Method {
	case methodCommandApproval:
		var p commandParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		a.threadID, a.turnID, a.itemID = p.ThreadID, p.TurnID, p.ItemID
		a.req = commandRequest(p, r.l.workspace)
	case methodFileChangeApproval:
		var p fileChangeParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		a.threadID, a.turnID, a.itemID = p.ThreadID, p.TurnID, p.ItemID
		r.mu.Lock()
		changes := r.changes[itemKey(p.ThreadID, p.ItemID)]
		r.mu.Unlock()
		a.req = fileChangeRequest(p, changes, r.l.workspace)
		// Under 完全权限 there is no writable range: every path is open.
		a.outside = !r.l.full && (len(changes) == 0 || outsideWritable(r.entries, changes, r.l.workspace))
	case methodPermissions:
		var p permissionsParams
		if err := json.Unmarshal(m.Params, &p); err != nil {
			return nil, err
		}
		a.threadID, a.turnID, a.itemID = p.ThreadID, p.TurnID, p.ItemID
		a.req = permissionsRequest(p, m.Params)
		var whole struct {
			Permissions json.RawMessage `json:"permissions"`
		}
		if json.Unmarshal(m.Params, &whole) == nil && string(whole.Permissions) != "null" {
			a.perms = whole.Permissions
		}
	}
	a.req.RequestID = string(a.id)
	a.ctx, a.cancel = context.WithCancel(r.judgeCtx)
	r.mu.Lock()
	r.asked[itemKey(a.threadID, a.itemID)] = true
	r.mu.Unlock()
	return a, nil
}

// judgeLoop judges the queued requests one at a time, in arrival order.
func (r *run) judgeLoop() {
	defer r.judging.Done()
	for {
		a := r.q.next()
		if a == nil {
			return
		}
		r.judge(a)
		r.q.done(a)
	}
}

func (r *run) judge(a *approval) {
	if r.q.isResolved(a) {
		return
	}
	j := executor.Judgement{Verdict: executor.Cancel}
	if r.judgeCtx.Err() == nil {
		j = r.cb.OnJudge(a.ctx, a.req)
	}
	if r.q.isResolved(a) {
		return // withdrawn while the owner was deciding
	}
	r.answer(a, j)
}

// answer replies to an approval request. A Decline with a message first
// puts the message into the request's turn with turn/steer, while the
// request is still pending (verification/task-1-v4.md P11); a message that
// cannot be delivered is returned in Result.Undelivered.
func (r *run) answer(a *approval, j executor.Judgement) {
	verdict, msg := j.Verdict, ""
	switch {
	case verdict == executor.Accept && a.method == methodFileChangeApproval && a.outside:
		verdict, msg = executor.Decline, outsideMessage
		r.e.logf("codexapp: declined an accepted file change outside the writable range")
	case verdict == executor.Decline:
		msg = j.Message
	}
	if msg != "" {
		r.steer(a, msg)
	}
	if a.method == methodPermissions {
		if r.l.full && verdict == executor.Accept && len(a.perms) > 0 {
			// 完全权限: what was asked for, for this turn.
			_ = r.c.reply(a.id, map[string]any{"permissions": a.perms, "scope": "turn"})
			return
		}
		// Never grant anything: an empty profile for this turn.
		_ = r.c.reply(a.id, map[string]any{"permissions": map[string]any{}, "scope": "turn"})
		return
	}
	_ = r.c.reply(a.id, map[string]any{"decision": string(verdict)})
}

func (r *run) steer(a *approval, msg string) {
	_, err := r.c.call(context.Background(), "turn/steer", map[string]any{
		"threadId":       a.threadID,
		"expectedTurnId": a.turnID,
		"input":          []map[string]any{{"type": "text", "text": msg, "text_elements": []any{}}},
	}, steerTimeout)
	if err != nil {
		r.e.logf("codexapp: %v", err)
		r.mu.Lock()
		r.undelivered = append(r.undelivered, msg)
		r.mu.Unlock()
	}
}

// canonID re-encodes a JSON-RPC id so the same id always has the same text.
func canonID(raw json.RawMessage) json.RawMessage {
	var v any
	if json.Unmarshal(raw, &v) != nil {
		return raw
	}
	b, err := json.Marshal(v)
	if err != nil {
		return raw
	}
	return b
}
