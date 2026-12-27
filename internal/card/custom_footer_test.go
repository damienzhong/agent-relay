package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/task"
)

// A custom model's card names it by its current name only: no 「自定义模型」,
// no provider model ID; a rename shows on the next card (第 6 版).
func TestCustomModelFooter(t *testing.T) {
	names := map[string]string{"cm-1": "DeepSeek 深度"}
	p := pen{d: larkDialect, loc: time.UTC, name: func(id string) string { return names[id] }}
	v := &taskView{Executor: "custom", Model: "cm-1", Effort: "max", Route: "你指定的极致档", State: "done", EndedMs: 1, ElapsedMs: 362000}
	f := p.footer(v)
	if !strings.Contains(f, "DeepSeek 深度 · ") || !strings.Contains(f, "强度 max（你指定的极致档）") ||
		strings.Contains(f, "cm-1") || strings.Contains(f, "自定义模型") || strings.Contains(f, "默认模型") || strings.Contains(f, "credits") {
		t.Fatalf("footer %q", f)
	}
	names["cm-1"] = "DeepSeek 主力"
	if f := p.footer(v); !strings.Contains(f, "DeepSeek 主力") || strings.Contains(f, "DeepSeek 深度") {
		t.Fatalf("after the rename: %q", f)
	}
	delete(names, "cm-1")
	if f := p.footer(v); !strings.Contains(f, "已删除的 AI 助手") {
		t.Fatalf("deleted: %q", f)
	}
}

// /status names custom models: the line, the task, a paused line's reason.
func TestCustomStatus(t *testing.T) {
	st := &task.Status{
		Tasks: []task.TaskStatus{{Number: 42, Executor: task.Custom, ModelRef: "cm-1", Name: "DeepSeek 主力", State: "running"}},
		Lines: []task.LineStatus{
			{Channel: "lark", Executor: task.Custom, ModelRef: "cm-1", Name: "DeepSeek 主力", State: "active"},
			{Channel: "dingtalk", Executor: task.Custom, ModelRef: "cm-2", Name: "本机 Qwen", State: "paused", Reason: task.PauseLoginExpired},
		}}
	c := statusCard(st, Lark, func(s string) string { return s })
	if !strings.Contains(c.Body, "Lark · DeepSeek 主力") || !strings.Contains(c.Body, "（DeepSeek 主力）") ||
		strings.Contains(c.Body, "custom") || strings.Contains(c.Body, "cm-1") || strings.Contains(c.Body, "自定义模型") {
		t.Fatalf("lark status:\n%s", c.Body)
	}
	text := status(st, DingTalk)
	if !strings.Contains(text, "钉钉 · 本机 Qwen") || !strings.Contains(text, "「本机 Qwen」的 API key 不对或已失效") {
		t.Fatalf("dingtalk status:\n%s", text)
	}
	st.Lines[0].Name = ""
	if c := statusCard(st, Lark, func(s string) string { return s }); !strings.Contains(c.Body, "已删除的 AI 助手") {
		t.Fatalf("deleted model:\n%s", c.Body)
	}
}

// A custom model's failed round says by name what went wrong; the footer
// counts tokens, not credits.
func TestCustomFailureAndTokens(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC, name: func(id string) string { return map[string]string{"cm-1": "DeepSeek 深度"}[id] }}
	v := &taskView{Executor: "custom", Model: "cm-1", State: "not_done", ErrorCode: "custom_balance", EndedMs: 1, TokensIn: 210000, TokensOut: 9400}
	c := p.notDone(v)
	if !strings.Contains(c.Body, "「DeepSeek 深度」所在账号余额不足") || strings.Contains(c.Body, "自定义模型") {
		t.Fatalf("not done:\n%s", c.Body)
	}
	if !strings.Contains(c.Footer, "输入 210k / 输出 9.4k token") || strings.Contains(c.Footer, "credits") {
		t.Fatalf("footer %q", c.Footer)
	}
	v.ErrorCode, v.Reason = "custom_key", task.PauseLoginExpired
	if c := p.needsOwner(v); !strings.Contains(c.Body, "「DeepSeek 深度」的 API key 不对或已失效，这一轮没能做。") {
		t.Fatalf("needs owner:\n%s", c.Body)
	}
	for n, want := range map[int64]string{980: "980", 9400: "9.4k", 12000: "12k", 210000: "210k", 1200000: "1.2M"} {
		if got := tokens(n); got != want {
			t.Errorf("tokens(%d) = %q, want %q", n, got, want)
		}
	}
}
