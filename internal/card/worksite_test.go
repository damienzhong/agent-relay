package card

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
	"agentrelay/internal/wt"
)

// A work site write's approval card: the site with production in red,
// the request as a code block, only this request let through, and the
// wait in the footer.
func TestWorkSiteApprovalCard(t *testing.T) {
	p := pen{d: larkDialect, loc: time.UTC}
	sum := wt.ConfirmPrefix + "调度中心（jobs）· 生产\nPOST https://jobs.example/trigger?id=3\n请求体：{\"a\":1}"
	c := p.approval(&approvalView{ApprovalID: 9, Number: 4, State: "pending", Summary: sum, RuleID: task.RuleWorkSiteWrite})
	for _, want := range []string{"#4 想在工作站点上做写操作", "<font color='red'>", "生产", "```\nPOST https://jobs.example/trigger?id=3\n请求体：{\"a\":1}\n```",
		"同意只放行上面这一个请求", "工作站点的写操作要先问你"} {
		if !strings.Contains(c.Body, want) {
			t.Errorf("body lacks %q:\n%s", want, c.Body)
		}
	}
	if !strings.Contains(c.Footer, "10 分钟内没回，按不同意处理") || len(c.Buttons) != 2 {
		t.Errorf("footer %q buttons %d", c.Footer, len(c.Buttons))
	}
	nonprod := strings.Replace(sum, "· 生产", "· 非生产", 1)
	if c := p.approval(&approvalView{Number: 4, State: "pending", Summary: nonprod, RuleID: task.RuleWorkSiteWrite}); strings.Contains(c.Body, "color='red'") {
		t.Errorf("non-production in red:\n%s", c.Body)
	}
}

// A long command is shown a step per line; AgentRelay's program run is
// told apart from its data.
func TestApprovalCommandCard(t *testing.T) {
	cmd := "mkdir -p /tmp/ar-z/home && cd /Users/me/agent-relay && go build -o /tmp/ar-z/agentrelay ./cmd/agentrelay; echo 'a && b' | cat"
	if got := splitCommand(cmd); got != "mkdir -p /tmp/ar-z/home &&\ncd /Users/me/agent-relay &&\ngo build -o /tmp/ar-z/agentrelay ./cmd/agentrelay;\necho 'a && b' |\ncat" {
		t.Fatalf("split:\n%s", got)
	}
	if splitCommand("git push && ls") != "git push && ls" {
		t.Fatal("a short command was split")
	}
	if s := impactOf("deny.agentrelay", scheduler.SummaryCommand+cmd); !strings.Contains(s, "运行一个 AgentRelay 程序") {
		t.Fatalf("program: %s", s)
	}
	if s := impactOf("deny.agentrelay", scheduler.SummaryCommand+"rm ~/Library/Application Support/AgentRelay/wt.json"); !strings.Contains(s, "数据目录") || strings.Contains(s, "运行一个") {
		t.Fatalf("data: %s", s)
	}
	p := pen{d: larkDialect, loc: time.UTC}
	c := p.approval(&approvalView{ApprovalID: 1, Number: 2, State: "pending", Summary: scheduler.SummaryCommand + cmd, RuleID: "deny.agentrelay"})
	if !strings.Contains(c.Body, "/tmp/ar-z/home &&\ncd ") {
		t.Fatalf("body:\n%s", c.Body)
	}
}
