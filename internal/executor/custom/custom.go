// Package custom is the executor of custom models (design 第 3–6 版): no CLI
// is installed or logged in; AgentRelay itself talks to the model over the
// OpenAI compatible /chat/completions API with function calls, runs the
// tools the model asks for after Policy judged each one, and goes on until
// the model gives its final reply.
//
// One executor serves every custom model. Request.Model carries the
// model's internal ID (custommodel.Model.ID), "" for the default model.
// The API key stays in this process: it is never put on a command line, in
// an environment, a log, a session file or an audit record.
package custom

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"agentrelay/internal/custommodel"
	"agentrelay/internal/executor"
	"agentrelay/internal/proc"
)

// ID is the executor of every custom model.
const ID executor.ID = "custom"

// MaxToolCalls is the design's runaway guard: one round makes at most 200
// tool calls.
const MaxToolCalls = 200

// Error codes of Result.ErrorCode.
const (
	CodeNoModel    = "custom_no_model"   // the internal ID names no model (deleted)
	CodeIncomplete = "custom_incomplete" // no address, or a remote model without a key
	CodeToolLimit  = "custom_tool_limit" // MaxToolCalls reached
	CodeSession    = "custom_session"    // the session file cannot be read or written
	// CodePrefix + custommodel.Kind for a failed request, for example
	// custom_key, custom_balance.
	CodePrefix = "custom_"
)

// Executor runs custom models.
type Executor struct {
	Models *custommodel.Store
	// HTTP is the client of the model services (custommodel.NewHTTPClient
	// with AgentRelay's proxy settings). Nil: http.DefaultClient.
	HTTP *http.Client
	// Sessions is the directory of the conversation files.
	Sessions string
	// Retry of busy and failing services; zero value: custommodel.DefaultRetry.
	Retry *custommodel.Retry
	// MaxToolCalls overrides MaxToolCalls when positive (tests).
	MaxToolCalls int
	// CommandTimeout bounds one run_command; 0: 10 minutes.
	CommandTimeout time.Duration
	Logf           func(format string, args ...any)
}

var _ executor.Executor = (*Executor)(nil)

// ID implements executor.Executor.
func (e *Executor) ID() executor.ID { return ID }

func (e *Executor) logf(format string, args ...any) {
	if e.Logf != nil {
		e.Logf(format, args...)
	}
}

// resolve finds the model a request names: its internal ID, the default
// for "", the 极致 tier for custommodel.Auto (the per-round tier choice is
// not made yet, and the design falls back to 极致 when it cannot judge).
func resolve(st custommodel.Settings, id string) (custommodel.Model, bool) {
	switch id {
	case "":
		id = st.Default
	case custommodel.Auto:
		id = st.Max
		if id == "" {
			id = st.Default
		}
	}
	return st.Model(id)
}

func failed(code, reply string) executor.Result {
	return executor.Result{Outcome: executor.Failed, ErrorCode: code, Reply: reply}
}

// Run implements executor.Executor.
func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	if e.Models == nil {
		return executor.Result{}, errors.New("custom: no model store")
	}
	st, err := e.Models.Load()
	if err != nil {
		return executor.Result{}, err
	}
	m, ok := resolve(st, req.Model)
	if !ok {
		return failed(CodeNoModel, "这个 AI 助手已经删掉了。在控制台给这条线路换一个 AI 助手。"), nil
	}
	if !e.Models.Complete(m) {
		res := failed(CodeIncomplete, "「"+m.Name+"」还没配完整：没填接口地址或 API key。回到电脑前，在控制台「连接」里点它的「去配置」。")
		res.NeedsOwner = executor.ConfigCheckFailed
		return res, nil
	}
	// The run has no process of its own: it is this one. Its start time
	// never matches after a restart, so recovery never stops anything.
	pid := os.Getpid()
	started, err := proc.StartTime(pid)
	if err != nil {
		started = time.Now()
	}
	if err := cb.OnStarted(pid, started); err != nil {
		return executor.Result{}, err
	}
	if sandboxed(req) && req.Env.TmpDir != "" {
		// As Kiro's 严格模式: caches and git config under TMPDIR, which the
		// sandbox writes (executor.SandboxDir).
		req.Env.Sandboxed = true
		if err := executor.PrepareSandbox(ctx, req.Env); err != nil {
			return executor.Result{}, err
		}
	}
	retry := custommodel.DefaultRetry
	if e.Retry != nil {
		retry = *e.Retry
	}
	r := &run{e: e, req: req, cb: cb, model: m, economy: !st.NoEconomy,
		client: &custommodel.Client{HTTP: e.HTTP, Key: e.Models.Key(m), Retry: retry}}
	return r.loop(ctx)
}

type run struct {
	e      *Executor
	req    executor.Request
	cb     executor.Callbacks
	model  custommodel.Model
	client *custommodel.Client
	sess   *session
	notice string
	mcp    *mcpSet // the run's MCP servers
	// economy is 经济模式 (custommodel.Settings.NoEconomy off).
	economy bool
	in      int64
	out     int64
	ctxPct  float64
	ctxOK   bool
}

// checkListed reads the provider's model list before anything is sent.
// When the model is not in it, the same series' model replaces it, else
// the default model (design 「模型下线」); the owner hears 「原来的 X 已下线，
// 已改用 Y」. A list that cannot be read is no reason to stop: the chat
// request reports what is wrong.
func (r *run) checkListed(ctx context.Context) {
	base := r.model.Base()
	if base == "" {
		return
	}
	ids, err := r.client.Models(ctx, base)
	if err != nil {
		r.e.logf("custom: model list of %s: %v", r.model.ID, err)
		return
	}
	for _, id := range ids {
		if id == r.model.Model {
			return
		}
	}
	old := r.model.Model
	if repl := custommodel.Replacement(old, ids); repl != "" {
		r.model.Model = repl
		r.model.Caps = mergeCaps(r.model.Caps, custommodel.CapsFor(r.model.Provider, repl))
	} else if st, err := r.e.Models.Load(); err == nil {
		def, ok := st.Model(st.Default)
		if !ok || def.ID == r.model.ID || !r.e.Models.Complete(def) {
			return
		}
		r.model = def
		r.client.Key = r.e.Models.Key(def)
	}
	r.notice = "原来的 " + old + " 已下线，已改用 " + r.model.Model
	r.cb.OnStep(executor.Step{Text: r.notice})
}

func mergeCaps(old, known custommodel.Caps) custommodel.Caps {
	if known.Tools || known.Images || known.Thinking {
		return known
	}
	return old
}

func (r *run) result(o executor.Outcome, reply, code string) executor.Result {
	if r.notice != "" && reply != "" {
		reply = "（" + r.notice + "）\n\n" + reply
	}
	res := executor.Result{Outcome: o, Reply: reply, ErrorCode: code, ContextPct: r.ctxPct, ContextKnown: r.ctxOK,
		InputTokens: r.in, OutputTokens: r.out}
	if r.sess != nil {
		res.SessionID = r.sess.ID
	}
	return res
}

func (r *run) maxCalls() int {
	if r.e.MaxToolCalls > 0 {
		return r.e.MaxToolCalls
	}
	return MaxToolCalls
}

func (r *run) loop(ctx context.Context) (executor.Result, error) {
	sess, err := openSession(r.e.Sessions, r.req.SessionID)
	if err != nil {
		r.e.logf("custom: session: %v", err)
		return r.result(executor.Failed, "上次的对话记录读不出来。发「/new」开个新会话再说一次。", CodeSession), nil
	}
	r.sess = sess
	sess.tmp = r.req.Env.TmpDir
	r.cb.OnSession(sess.ID)
	r.checkListed(ctx)
	if ctx.Err() != nil {
		return r.result(executor.Cancelled, "", ""), nil
	}
	prompt := r.req.Prompt
	if len(r.req.Images) > 0 && !r.model.Caps.Images {
		if text, by, ok := r.e.describeImages(ctx, r.req.Images, r.req.Env.TmpDir); ok {
			prompt += text
			r.notice = joinNotice(r.notice, "「"+r.model.Name+"」看不了图片，已由「"+by+"」把图片转成文字")
		} else {
			r.notice = joinNotice(r.notice, "「"+r.model.Name+"」看不了图片，也没有能看图片的模型，只给了图片的路径")
		}
	}
	sess.Messages = append(sess.Messages, stored{Role: "user", Content: prompt, ImagePaths: r.req.Images})
	if err := sess.save(); err != nil {
		return r.result(executor.Failed, "对话记录写不进去。", CodeSession), nil
	}
	sys := systemPrompt(r.req)
	if sandboxed(r.req) && r.req.Env.TmpDir != "" {
		defer func() { _ = makeWritable(rulesCopy(r.req)); _ = os.RemoveAll(rulesCopy(r.req)) }()
	}
	r.mcp = startMCP(ctx, r.req)
	defer r.mcp.close()
	for _, n := range r.mcp.notes {
		r.e.logf("custom: MCP %s", n)
	}
	tools := append(toolDecls(), r.mcp.tools()...)
	calls := 0
	for {
		msgs := append([]custommodel.Message{{Role: "system", Content: sys}}, sess.wire(r.model.Caps.Images, r.economy)...)
		resp, err := r.client.Chat(ctx, r.model.Endpoint(), custommodel.ChatRequest{Model: r.model.Model, Messages: msgs,
			Tools: tools, Effort: r.effort(), MaxTokens: r.model.MaxOutput})
		if ctx.Err() != nil {
			return r.result(executor.Cancelled, "", ""), nil
		}
		var ce *custommodel.Error
		if errors.As(err, &ce) {
			r.e.logf("custom: %s: %s", r.model.ID, ce.Detail)
			msg := ce.Message(r.model.Name)
			if ce.Kind == custommodel.ErrBalance && r.model.Provider == custommodel.DeepSeek {
				msg += "充值：" + custommodel.DeepSeekTopUp
			}
			res := r.result(executor.Failed, msg, CodePrefix+string(ce.Kind))
			if ce.Kind == custommodel.ErrKey {
				res.NeedsOwner = executor.LoginExpired
			}
			return res, nil
		}
		if err != nil {
			return executor.Result{}, err
		}
		r.cb.OnOutput()
		r.usage(resp.Usage)
		sess.Messages = append(sess.Messages, stored{Role: "assistant", Content: resp.Content, Reasoning: resp.Reasoning, ToolCalls: resp.ToolCalls})
		if len(resp.ToolCalls) == 0 {
			if err := sess.save(); err != nil {
				r.e.logf("custom: session save: %v", err)
			}
			return r.result(executor.Succeeded, resp.Content, ""), nil
		}
		for i, tc := range resp.ToolCalls {
			calls++
			if calls > r.maxCalls() {
				for _, rest := range resp.ToolCalls[i:] {
					sess.Messages = append(sess.Messages, stored{Role: "tool", ToolCallID: rest.ID, Content: "没执行：这一轮的工具调用到了上限。"})
				}
				_ = sess.save()
				return r.result(executor.Failed, fmt.Sprintf("「%s」这一轮已经用了 %d 次工具还没做完，先停下了。看看做到哪了，再发一句让它接着做。", r.model.Name, r.maxCalls()), CodeToolLimit), nil
			}
			out, cancelled := r.tool(ctx, tc)
			sess.Messages = append(sess.Messages, stored{Role: "tool", ToolCallID: tc.ID, Content: out})
			if cancelled || ctx.Err() != nil {
				for _, rest := range resp.ToolCalls[i+1:] {
					sess.Messages = append(sess.Messages, stored{Role: "tool", ToolCallID: rest.ID, Content: "没执行：任务被停下。"})
				}
				_ = sess.save()
				return r.result(executor.Cancelled, "", ""), nil
			}
			// Saved after every step, so a restart goes on from the last one.
			if err := sess.save(); err != nil {
				r.e.logf("custom: session save: %v", err)
			}
		}
	}
}

// effort is the request's thinking effort: the run's, else the model's,
// limited to what the model takes. An effort the model lacks goes to the
// nearest one above it (the automatic choice speaks kiro-cli's low,
// medium, high, xhigh; DeepSeek takes off, low, high, max).
func (r *run) effort() string {
	want := r.req.Effort
	if want == "" {
		want = r.model.Effort
	}
	has := func(e string) bool {
		for _, x := range r.model.Caps.Efforts {
			if x == e {
				return true
			}
		}
		return false
	}
	for _, e := range append([]string{want}, nearer[want]...) {
		if e != "" && has(e) {
			return e
		}
	}
	return ""
}

// nearer are the efforts tried, in order, when the model lacks one.
var nearer = map[string][]string{"medium": {"high"}, "xhigh": {"max", "high"}, "max": {"xhigh", "high"}, "low": {"medium"}}

func (r *run) usage(u custommodel.Usage) {
	r.in += u.Input
	r.out += u.Output
	if c := r.model.Caps.Context; c > 0 && u.Input > 0 {
		r.ctxPct, r.ctxOK = float64(u.Input)*100/float64(c), true
		if r.ctxPct > 100 {
			r.ctxPct = 100
		}
	}
}

// systemPrompt is what the model reads before every turn: how to work and
// reply, the folders, and the project's and the owner's rules (rulesPrompt).
func systemPrompt(req executor.Request) string {
	var b strings.Builder
	b.WriteString("你是在主人的 Mac 上干活的编程助手。用提供的工具读文件、改文件、跑命令，做完再回复。\n")
	b.WriteString("工作目录：" + req.Workspace + "。相对路径按它算。\n")
	if len(req.MoreFolders) > 0 {
		b.WriteString("这个工作区的其他文件夹（按绝对路径改）：" + strings.Join(req.MoreFolders, "、") + "\n")
	}
	if req.Inbox != "" {
		b.WriteString("主人发来的附件在 " + req.Inbox + "，只能读，不能写。\n")
	}
	b.WriteString("工具结果太长时会截断，并告诉你怎么读后面的部分。\n")
	b.WriteString(executor.FileReturnInstructions + "\n")
	home := req.Env.Home
	if sandboxed(req) && req.Env.TmpDir != "" && home != "" {
		// 严格模式: the owner's steering and skills from a read-only copy.
		h, err := copyRules(req)
		if err != nil {
			h = ""
		}
		home = h
	}
	b.WriteString(rulesPrompt(req.Workspace, home))
	return b.String()
}

func joinNotice(a, b string) string {
	if a == "" {
		return b
	}
	return a + "；" + b
}
