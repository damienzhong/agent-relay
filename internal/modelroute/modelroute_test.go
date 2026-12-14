package modelroute

import (
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	r, err := Parse("好的\n{\"tier\":\"Sonnet\",\"effort\":\"medium\",\"reason\":\"一般改代码，涉及两个文件和一个测试\"}")
	if err != nil || r.Tier != Sonnet || r.Effort != "medium" || r.Reason != "一般改代码，涉及两个文件" {
		t.Fatalf("%+v %v", r, err)
	}
	for _, bad := range []string{"", "不知道", `{"tier":"gpt","effort":"low"}`, `{"tier":"opus","effort":"max"}`, `{"tier":"opus"`} {
		if _, err := Parse(bad); err == nil {
			t.Errorf("%q parsed", bad)
		}
	}
}

// The tier's newest model the account has; none of the tier: "".
func TestModel(t *testing.T) {
	ids := []string{"claude-sonnet-4.5", "claude-haiku-5.5", "claude-sonnet-5.5", "claude-opus-5", "claude-opus-5.5-1m", "grok-4.7"}
	for tier, want := range map[Tier]string{Haiku: "claude-haiku-5.5", Sonnet: "claude-sonnet-5.5", Opus: "claude-opus-5.5-1m", None: ""} {
		if got := Model(ids, tier); got != want {
			t.Errorf("%v: %q, want %q", tier, got, want)
		}
	}
	if got := Model([]string{"grok-4.7", "kimi-k3"}, Opus); got != "" {
		t.Errorf("no Claude: %q", got)
	}
}

func TestRaiseAndTierOf(t *testing.T) {
	if r := Raise(Route{Tier: Haiku, Effort: "low"}, Opus, "high"); r.Tier != Opus || r.Effort != "high" {
		t.Fatalf("raise %+v", r)
	}
	if r := Raise(Route{Tier: Opus, Effort: "xhigh"}, Sonnet, "medium"); r.Tier != Opus || r.Effort != "xhigh" {
		t.Fatalf("keep %+v", r)
	}
	if TierOf("claude-opus-5.5") != Opus || TierOf("grok-4.7") != None {
		t.Fatal("TierOf")
	}
}

func TestPrompt(t *testing.T) {
	p := Prompt(strings.Repeat("鳌", 4000), true, true, "")
	if !strings.Contains(p, "接着已有会话") || !strings.Contains(p, "附带了图片") || strings.Count(p, "鳌") != 3000 {
		t.Fatal("prompt")
	}
	p = Prompt("继续", true, false, "  修复登录页\n按钮  "+strings.Repeat("长", 80))
	if !strings.Contains(p, "这条消息是接着已有会话发的，会话标题：「修复登录页 按钮 "+strings.Repeat("长", 51)+"」。") ||
		strings.Contains(p, "附带了图片") {
		t.Fatalf("prompt with a title:\n%s", p)
	}
	if p := Prompt("查一下", false, false, ""); strings.Contains(p, "接着已有会话") {
		t.Fatal("a new task is not a follow-up")
	}
}

// The footer's words for an automatic choice are fixed: the first choice
// says what it is, a round that goes up says so, the rest say nothing.
func TestNote(t *testing.T) {
	for _, c := range []struct {
		prev, got Tier
		want      string
	}{
		{None, Opus, "自动选的最强档"},
		{None, Sonnet, "自动选的中档"},
		{None, Haiku, "自动选的快档"},
		{Sonnet, Opus, "升到最强档"},
		{Haiku, Sonnet, "升到中档"},
		{Opus, Opus, ""},
		{Opus, Haiku, ""}, // kept at the higher tier: Raise has made got == prev
		{Sonnet, None, ""},
	} {
		if got := Note(c.prev, c.got); got != c.want {
			t.Errorf("Note(%v, %v) = %q, want %q", c.prev, c.got, got, c.want)
		}
	}
}
