// Package guard is the Kiro PreToolUse hook `agentrelay guard` and the
// guard.sock service in the background that answers it (design「Kiro
// 执行器」and「macOS 分发及启动」).
//
// kiro-cli runs the hook before every tool call with the hook input on
// stdin. The hook sends it, with AGENTRELAY_TASK and AGENTRELAY_RUN from its
// environment, to the socket in AGENTRELAY_SOCKET and exits as the
// background replies: 0 lets the tool run, 2 blocks it and stderr goes to
// the model. Everything that goes wrong (no input, no socket, a timeout, a
// broken reply) blocks, because kiro-cli lets the tool run when a hook is
// missing, fails otherwise or times out (verification/task-1-v4.md P8).
//
// The service only answers peers that are AgentRelay's own executable at
// the app's actual location, outside any sandbox, with the kiro-cli process
// registered for the run among their ancestors: the sandboxes do not stop
// the AI from connecting to the socket (P18).
package guard

import (
	"context"
	"encoding/json"
	"sync"
	"time"
)

const (
	// ExitAllow lets the tool run.
	ExitAllow = 0
	// ExitBlock blocks the tool; kiro-cli hands stderr to the model.
	ExitBlock = 2

	// NormalTimeout bounds a hook call, from the hook's start to the reply.
	NormalTimeout = 5 * time.Second
	// ProxyTimeout bounds a hook call during which AgentRelay performs the
	// action itself (a push or PR through PushProxy, up to 120 s). The
	// background asks for it with a wait line, see ExtendDeadline. The
	// hook's own timeout in the agent configuration is 150 s.
	ProxyTimeout = 130 * time.Second

	// MaxInput is the largest hook input accepted (fs_write carries the
	// whole file text).
	MaxInput = 32 << 20
	// maxReply is the largest reply line the hook reads.
	maxReply = 1 << 20

	// serverMargin is how much earlier than the hook's deadline the
	// service gives up on the judge and replies itself, so the hook gets a
	// reply rather than a timeout.
	serverMargin = 500 * time.Millisecond
)

// The timeouts in use; tests shorten them.
var (
	normalTimeout = NormalTimeout
	proxyTimeout  = ProxyTimeout
)

// The environment variables the hook reads; kiro-cli passes its own
// environment (executor.Request.KiroEnv) to hook commands.
const (
	EnvTask   = "AGENTRELAY_TASK"
	EnvRun    = "AGENTRELAY_RUN"
	EnvSocket = "AGENTRELAY_SOCKET"
)

// request is the one line the hook sends.
type request struct {
	Task  string          `json:"task"`
	Run   string          `json:"run"`
	Input json.RawMessage `json:"input"`
}

// reply is a line the service sends: either a wait line (Wait, the hook
// extends its deadline to ProxyTimeout) or the final reply (Exit set).
type reply struct {
	Wait   bool   `json:"wait,omitempty"`
	Exit   *int   `json:"exit,omitempty"`
	Stderr string `json:"stderr,omitempty"`
}

// HookInput is the PreToolUse input kiro-cli 3.8.2 writes to the hook's
// stdin (verification/task-1-v3.md, testdata in internal/executor/kiro).
type HookInput struct {
	HookEventName string          `json:"hook_event_name"`
	SessionID     string          `json:"session_id"`
	Cwd           string          `json:"cwd"`
	ToolName      string          `json:"tool_name"`
	ToolInput     json.RawMessage `json:"tool_input"`
}

type deadlineKey struct{}

// extension is carried in the judge's context; the service waits on ch.
type extension struct {
	once sync.Once
	ch   chan struct{}
}

// ExtendDeadline tells the guard service that the action being judged is
// performed by AgentRelay itself and may take up to ProxyTimeout: call it
// from Callbacks.Judge before handing a push or PR to PushProxy. The service
// then tells the hook to keep waiting. It reports whether ctx came from the
// guard service; for Codex it does nothing and returns false.
func ExtendDeadline(ctx context.Context) bool {
	e, ok := ctx.Value(deadlineKey{}).(*extension)
	if !ok {
		return false
	}
	e.once.Do(func() { close(e.ch) })
	return true
}
