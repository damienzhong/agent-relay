package scheduler

import (
	"strings"
	"testing"

	"agentrelay/internal/task"
)

// Guard (design「Kiro 执行器」工作区里的钩子和 MCP 配置): every run gets the
// configuration files the owner let run on the setup page, so the Kiro
// executor can compare them with the folder's files before it starts.
func TestRunCarriesTrustedKiroConfig(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	sum := strings.Repeat("a", 64)
	f.sql(`INSERT INTO kiro_config_trust (path, sha256, trusted_at) VALUES ('/synthetic/ws/.kiro/hooks/fmt.json', ?, 0)`, sum)
	f.send(f.text(chatA, "/new 做点事"))
	f.started(task.Kiro)
	reqs := f.exec[task.Kiro].requests()
	if len(reqs) == 0 || len(reqs[0].TrustedConfig) != 1 || reqs[0].TrustedConfig["/synthetic/ws/.kiro/hooks/fmt.json"] != sum {
		t.Fatalf("requests %+v", reqs)
	}
}
