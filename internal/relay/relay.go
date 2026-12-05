// Package relay is the first runnable path: DingTalk owner direct messages
// become read-only tasks on one executor, one at a time, with text replies.
// Cards, SQLite persistence and the setup wizard come in later tasks.
package relay

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/im/dingtalk"
	"agentrelay/internal/snapshot"
)

const (
	queueSize  = 5
	maxReply   = 3000
	dedupTTL   = 24 * time.Hour
	replyLimit = 30 * time.Second
)

type job struct {
	id    string
	text  string
	reply dingtalk.Reply
}

// Relay owns the single run slot and the bounded queue.
type Relay struct {
	Exec      executor.Executor
	Workspace string // authorized project root
	ViewRoot  string // parent of per-task snapshots
	Owner     dingtalk.Owner
	Challenge *dingtalk.Challenge
	SaveOwner func(dingtalk.Owner) error
	Log       *log.Logger

	mu      sync.Mutex
	seen    map[string]time.Time
	queue   chan job
	current string
	cancel  context.CancelFunc
}

func (r *Relay) init() {
	if r.queue == nil {
		r.queue = make(chan job, queueSize)
		r.seen = map[string]time.Time{}
	}
}

// Run processes queued tasks until ctx is done.
func (r *Relay) Run(ctx context.Context) {
	r.mu.Lock()
	r.init()
	r.mu.Unlock()
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-r.queue:
			r.runJob(ctx, j)
		}
	}
}

// Handle is the dingtalk.Handler.
func (r *Relay) Handle(m dingtalk.Message, reply dingtalk.Reply) {
	r.mu.Lock()
	r.init()
	now := time.Now()
	for k, t := range r.seen {
		if now.Sub(t) > dedupTTL {
			delete(r.seen, k)
		}
	}
	if _, dup := r.seen[m.MsgID]; dup || m.MsgID == "" {
		r.mu.Unlock()
		return
	}
	r.seen[m.MsgID] = now

	if !r.Owner.Bound() {
		owner, err := r.Challenge.Redeem(m, now)
		if err != nil {
			r.mu.Unlock()
			r.Log.Printf("忽略未绑定时的消息：%v", err)
			return
		}
		if err := r.SaveOwner(owner); err != nil {
			r.mu.Unlock()
			r.Log.Printf("保存绑定失败：%v", err)
			return
		}
		r.Owner = owner
		r.mu.Unlock()
		r.Log.Printf("已绑定本人单聊")
		r.send(reply, "绑定成功。之后直接发代码阅读任务即可，发「停止」可中止当前任务。")
		return
	}
	if !r.Owner.Matches(m) {
		r.mu.Unlock()
		r.Log.Printf("忽略非本人或非单聊消息")
		return
	}

	text := strings.TrimSpace(m.Text)
	if text == "停止" || strings.HasPrefix(text, "停止 ") {
		want := strings.TrimSpace(strings.TrimPrefix(text, "停止"))
		cur, cancel := r.current, r.cancel
		r.mu.Unlock()
		switch {
		case cancel == nil:
			r.send(reply, "当前没有运行中的任务。")
		case want != "" && want != cur:
			r.send(reply, fmt.Sprintf("运行中的任务是 %s，不是 %s。", cur, want))
		default:
			cancel()
			r.send(reply, fmt.Sprintf("正在停止任务 %s。", cur))
		}
		return
	}
	if text == "" {
		r.mu.Unlock()
		return
	}
	j := job{id: newID(), text: text, reply: reply}
	ahead := len(r.queue)
	if r.current != "" {
		ahead++
	}
	select {
	case r.queue <- j:
		r.mu.Unlock()
		r.Log.Printf("接单 %s，前面 %d 个", j.id, ahead)
		r.send(reply, fmt.Sprintf("已接单 %s（前面还有 %d 个）。Codex 只读执行中。", j.id, ahead))
	default:
		r.mu.Unlock()
		r.send(reply, fmt.Sprintf("队列已满（最多 %d 个），请稍后再发。", queueSize))
	}
}

func (r *Relay) runJob(ctx context.Context, j job) {
	jctx, cancel := context.WithCancel(ctx)
	defer cancel()
	r.mu.Lock()
	r.current, r.cancel = j.id, cancel
	r.mu.Unlock()
	defer func() {
		r.mu.Lock()
		r.current, r.cancel = "", nil
		r.mu.Unlock()
	}()

	start := time.Now()
	view := filepath.Join(r.ViewRoot, j.id)
	st, err := snapshot.Copy(r.Workspace, view, snapshot.DefaultLimits)
	defer snapshot.Remove(view)
	if err != nil {
		r.Log.Printf("任务 %s 准备快照失败：%v", j.id, err)
		r.send(j.reply, fmt.Sprintf("任务 %s 失败：无法准备只读快照。", j.id))
		return
	}
	note := ""
	if st.Truncated {
		note = "\n\n（项目较大，快照只包含部分文件。）"
	}
	res, err := r.Exec.Run(jctx, executor.Request{TaskID: j.id, Workdir: view, Prompt: j.text}, func(executor.Progress) {})
	dur := time.Since(start).Round(time.Second)
	if err != nil {
		r.Log.Printf("任务 %s 无法执行：%v", j.id, err)
		r.send(j.reply, fmt.Sprintf("任务 %s 无法执行：%s", j.id, Redact(err.Error())))
		return
	}
	r.Log.Printf("任务 %s 结束：%s，用时 %s，快照 %d 个文件", j.id, res.Outcome, dur, st.Files)
	var head string
	switch res.Outcome {
	case executor.Succeeded:
		head = fmt.Sprintf("任务 %s 完成（%s）", j.id, dur)
	case executor.Cancelled:
		head = fmt.Sprintf("任务 %s 已停止（%s）", j.id, dur)
	default:
		head = fmt.Sprintf("任务 %s 失败（%s）", j.id, dur)
	}
	body := Redact(res.Summary)
	if body == "" {
		body = "（没有输出）"
	}
	r.send(j.reply, head+"\n\n"+Truncate(body, maxReply)+note)
}

func (r *Relay) send(reply dingtalk.Reply, text string) {
	ctx, cancel := context.WithTimeout(context.Background(), replyLimit)
	defer cancel()
	if err := reply(ctx, text); err != nil {
		r.Log.Printf("回复失败：%v", err)
	}
}

func newID() string {
	b := make([]byte, 3)
	rand.Read(b)
	return "T" + time.Now().Format("0102") + "-" + hex.EncodeToString(b)
}

var secretPatterns = regexp.MustCompile(`(?i)(eyJ[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]{10,}\.[A-Za-z0-9_-]*` +
	`|sk-[A-Za-z0-9_-]{16,}|gh[pousr]_[A-Za-z0-9]{20,}|AKIA[0-9A-Z]{16}|xox[abpr]-[A-Za-z0-9-]{10,}` +
	`|-----BEGIN [A-Z ]*PRIVATE KEY-----[\s\S]*?-----END [A-Z ]*PRIVATE KEY-----` +
	`|(?:password|passwd|secret|token|api[_-]?key)\s*[:=]\s*\S{6,})`)

// Redact masks common credential shapes before text leaves the machine.
func Redact(s string) string { return secretPatterns.ReplaceAllString(s, "[已隐藏]") }

// Truncate limits s to n runes.
func Truncate(s string, n int) string {
	rs := []rune(s)
	if len(rs) <= n {
		return s
	}
	return string(rs[:n]) + "…（已截断）"
}

// EnsureDir creates a private directory.
func EnsureDir(p string) error { return os.MkdirAll(p, 0o700) }
