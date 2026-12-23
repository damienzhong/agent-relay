package ops

import (
	"strconv"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/kirousage"
	"agentrelay/internal/scheduler"
)

func (f *fixture) words() []string {
	f.rec.mu.Lock()
	defer f.rec.mu.Unlock()
	var out []string
	for _, r := range f.rec.all {
		out = append(out, r.Word)
	}
	return out
}

// 夜里（默认 23:00–8:00）：进度攒着，要拍板的和出问题的照发；到早上合成一条早报，
// 只发一次。夜里设成「不区分」时照常发。
func TestNightHoldsProgress(t *testing.T) {
	f := newFixture(t)
	f.clock.t = time.Date(2026, 12, 7, 23, 30, 0, 0, time.UTC)
	o := f.ops(0)
	o.Notice(f.ctx, scheduler.NoticeTeamProgress, "AI 团队 · T-3 开始了\n分享到微信")
	o.Notice(f.ctx, scheduler.NoticeTeamProgress, "AI 团队 · T-3 做完了\n分享到微信")
	o.Notice(f.ctx, scheduler.NoticeTeam, "AI 团队 · T-4 没有自动开始\n原因")
	o.Titled(f.ctx, scheduler.NoticeTeamDesign, "请审核", "正文", "正文", 3, 16)
	if w := strings.Join(f.words(), ","); w != "team,team_design" {
		t.Fatalf("night sent %s", w)
	}
	f.clock.t = time.Date(2026, 12, 8, 7, 50, 0, 0, time.UTC)
	f.check(o)
	if len(f.words()) != 2 {
		t.Fatalf("morning too early %v", f.words())
	}
	f.clock.t = time.Date(2026, 12, 8, 8, 10, 0, 0, time.UTC)
	f.check(o)
	f.check(o)
	var morning []string
	for _, r := range f.rec.all {
		if r.Word == scheduler.NoticeMorning {
			morning = append(morning, r.Text)
		}
	}
	if len(morning) != 1 || !strings.Contains(morning[0], "攒下的 2 条") || !strings.Contains(morning[0], "23:30 AI 团队 · T-3 开始了") || strings.Contains(morning[0], "分享到微信") {
		t.Fatalf("morning %q", morning)
	}
	f.settings.Quiet = "off"
	f.clock.t = time.Date(2026, 12, 8, 23, 30, 0, 0, time.UTC)
	n := len(f.rec.all)
	o.Notice(f.ctx, scheduler.NoticeTeamProgress, "AI 团队 · T-5 开始了")
	if len(f.rec.all) != n+1 {
		t.Fatal("quiet off still held")
	}
}

func TestParseQuiet(t *testing.T) {
	for in, want := range map[string]string{"": "23 8 true true", "off": "0 0 false true", "0-7": "0 7 true true", "22-22": "22 22 false true", "25-7": "0 0 false false", "x": "0 0 false false"} {
		f, to, on, ok := ParseQuiet(in)
		if got := strings.Join([]string{itoa(f), itoa(to), btoa(on), btoa(ok)}, " "); got != want {
			t.Errorf("%q: %s, want %s", in, got, want)
		}
	}
}

func itoa(i int) string { return strconv.Itoa(i) }
func btoa(b bool) string {
	if b {
		return "true"
	}
	return "false"
}

// 额度：剩 20% 提醒一次，剩 5% 再提醒一次，同一档不重复；下个计费周期重新算。
func TestQuotaReminders(t *testing.T) {
	f := newFixture(t)
	reset := time.Date(2027, 1, 1, 0, 0, 0, 0, time.UTC)
	used := 7000.0
	f.usage = func() (*kirousage.Usage, error) { return &kirousage.Usage{Used: used, Limit: 10000, Reset: reset}, nil }
	o := f.ops(0)
	count := func() int {
		n := 0
		for _, w := range f.words() {
			if w == scheduler.NoticeQuota {
				n++
			}
		}
		return n
	}
	f.check(o)
	if count() != 0 {
		t.Fatal("reminded at 30%")
	}
	used = 8100
	f.check(o)
	f.check(o)
	if count() != 1 {
		t.Fatalf("20%%: %d", count())
	}
	used = 9600
	f.clock.t = time.Date(2026, 12, 7, 23, 30, 0, 0, time.UTC) // at night too
	f.check(o)
	f.check(o)
	if count() != 2 {
		t.Fatalf("5%%: %d", count())
	}
	reset, used = time.Date(2027, 2, 1, 0, 0, 0, 0, time.UTC), 8500
	f.check(o)
	if count() != 3 {
		t.Fatalf("next period: %d", count())
	}
}
