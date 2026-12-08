package codexapp

import (
	"encoding/json"

	"agentrelay/internal/executor"
	"agentrelay/internal/policy"
)

// item is the part of a ThreadItem the executor reads.
type item struct {
	Type           string          `json:"type"`
	ID             string          `json:"id"`
	Text           string          `json:"text"`
	Command        string          `json:"command"`
	Cwd            string          `json:"cwd"`
	CommandActions []commandAction `json:"commandActions"`
	Status         string          `json:"status"`
	ExitCode       *int            `json:"exitCode"`
	Changes        []fileChange    `json:"changes"`
	Server         string          `json:"server"`
	Tool           string          `json:"tool"`
	Path           string          `json:"path"`
}

type itemNotification struct {
	Item     item   `json:"item"`
	ThreadID string `json:"threadId"`
	TurnID   string `json:"turnId"`
}

type turnError struct {
	Message        string          `json:"message"`
	CodexErrorInfo json.RawMessage `json:"codexErrorInfo"`
}

type turnNotification struct {
	ThreadID string `json:"threadId"`
	Turn     struct {
		ID     string     `json:"id"`
		Status string     `json:"status"`
		Error  *turnError `json:"error"`
		Items  []item     `json:"items"`
	} `json:"turn"`
}

// actionItems are the items that do something on the Mac; every one of
// them should have come with an approval request.
var actionItems = map[string]bool{
	"commandExecution": true, "fileChange": true, "mcpToolCall": true, "dynamicToolCall": true,
	"webSearch": true, "imageView": true, "imageGeneration": true,
}

func itemKey(thread, id string) string { return thread + "\x00" + id }

func (r *run) onNotify(m message) {
	switch m.Method {
	case "item/started":
		var n itemNotification
		if json.Unmarshal(m.Params, &n) == nil {
			r.itemStarted(n)
		}
	case "item/completed":
		var n itemNotification
		if json.Unmarshal(m.Params, &n) == nil {
			r.itemCompleted(n)
		}
	case "turn/completed":
		var n turnNotification
		if json.Unmarshal(m.Params, &n) == nil {
			r.turnCompleted(n)
		}
	case "serverRequest/resolved":
		var n struct {
			RequestID json.RawMessage `json:"requestId"`
		}
		if json.Unmarshal(m.Params, &n) == nil && r.q != nil {
			r.q.resolve(canonID(n.RequestID))
		}
	}
}

func (r *run) itemStarted(n itemNotification) {
	switch n.Item.Type {
	case "commandExecution":
		r.step(stepText(n.Item.Command, n.Item.CommandActions))
	case "fileChange":
		r.mu.Lock()
		r.changes[itemKey(n.ThreadID, n.Item.ID)] = n.Item.Changes
		r.mu.Unlock()
		r.step(fileStep(len(n.Item.Changes)))
	}
}

func (r *run) itemCompleted(n itemNotification) {
	it := n.Item
	key := itemKey(n.ThreadID, it.ID)
	r.mu.Lock()
	main := n.ThreadID == r.threadID
	switch it.Type {
	case "agentMessage":
		if main {
			r.reply = it.Text
		}
	case "commandExecution":
		if it.ExitCode != nil {
			if t := executor.RecognizeTest(it.Command, *it.ExitCode); t != nil {
				r.test = t
			}
		}
	}
	asked := r.asked[key]
	delete(r.changes, key)
	r.mu.Unlock()
	if actionItems[it.Type] && !asked && r.e.Unjudged != nil {
		r.e.Unjudged(r.req, unjudgedAction(it, r.l.workspace))
	}
}

// unjudgedAction describes an item that ran without an approval request,
// for the audit record with decision source executor_auto.
func unjudgedAction(it item, workspace string) executor.ActionRequest {
	a := policy.Action{Executor: "codex", Cwd: it.Cwd}
	if a.Cwd == "" {
		a.Cwd = workspace
	}
	switch it.Type {
	case "commandExecution":
		a.Kind, a.Command = policy.KindCommand, it.Command
	case "fileChange":
		a.Kind, a.RawTool = policy.KindWrite, "apply_patch"
		for _, c := range it.Changes {
			a.Paths = append(a.Paths, c.Path)
			if mp := deref(c.Kind.MovePath); mp != "" {
				a.Paths = append(a.Paths, mp)
			}
		}
	case "imageView":
		a.Kind, a.Paths, a.RawTool = policy.KindRead, []string{it.Path}, "view_image"
	case "mcpToolCall":
		a.Kind, a.RawTool = policy.KindTool, "mcp:"+it.Server+"/"+it.Tool
	case "dynamicToolCall":
		a.Kind, a.RawTool = policy.KindTool, "dynamic:"+it.Tool
	default:
		a.Kind, a.RawTool = policy.KindTool, it.Type
	}
	return executor.ActionRequest{Action: a, Fingerprint: fingerprint("item/"+it.Type, a.Command+"\x00"+a.RawTool, a.Cwd), ItemID: it.ID}
}

func (r *run) turnCompleted(n turnNotification) {
	r.mu.Lock()
	if n.ThreadID != r.threadID || r.threadID == "" {
		r.mu.Unlock()
		return // a sub-agent's turn
	}
	r.status = n.Turn.Status
	r.turnErr = n.Turn.Error
	if r.reply == "" {
		for _, it := range n.Turn.Items {
			if it.Type == "agentMessage" && it.Text != "" {
				r.reply = it.Text
			}
		}
	}
	r.mu.Unlock()
	r.turnOnce.Do(func() { close(r.turnDone) })
}

// unauthorized reports whether a turn error is the HTTP 401 of a missing or
// expired login: codexErrorInfo "unauthorized", or any variant with
// httpStatusCode 401 (verification/task-1-v4.md P41).
func unauthorized(e *turnError) bool {
	if e == nil || len(e.CodexErrorInfo) == 0 {
		return false
	}
	var s string
	if json.Unmarshal(e.CodexErrorInfo, &s) == nil {
		return s == "unauthorized"
	}
	var variants map[string]struct {
		HTTPStatusCode *int `json:"httpStatusCode"`
	}
	if json.Unmarshal(e.CodexErrorInfo, &variants) != nil {
		return false
	}
	for _, v := range variants {
		if v.HTTPStatusCode != nil && *v.HTTPStatusCode == 401 {
			return true
		}
	}
	return false
}

// errorKind returns the codexErrorInfo string variant, "" for the others.
func errorKind(e *turnError) string {
	if e == nil {
		return ""
	}
	var s string
	_ = json.Unmarshal(e.CodexErrorInfo, &s)
	return s
}
