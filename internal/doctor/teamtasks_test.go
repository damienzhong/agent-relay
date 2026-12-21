package doctor

import (
	"strings"
	"testing"
	"time"

	"agentrelay/internal/control"
)

func TestCheckTeamTasks(t *testing.T) {
	now := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	if f := CheckTeamTasks(nil, now); f.Level != OK || f.Text != "没有正在执行的" {
		t.Fatalf("%+v", f)
	}
	f := CheckTeamTasks([]control.TeamTask{
		{Code: "T-3", Title: "账本", Member: "独立验收", Tool: "kiro", Session: "sess_1", Since: now.Add(-5 * time.Minute)},
		{Code: "T-4", Title: "报表", Member: "复核", Tool: "claude", Since: now.Add(-30 * time.Second)},
	}, now)
	for _, want := range []string{"2 件正在执行", "T-3 账本（独立验收 · Kiro，会话 sess_1，已执行 5m0s）", "T-4 报表（复核 · Claude Code，会话 新的专属会话，已执行 30s）", "停后台或装新版前先等它们做完"} {
		if !strings.Contains(f.Text, want) {
			t.Errorf("lacks %q: %s", want, f.Text)
		}
	}
}
