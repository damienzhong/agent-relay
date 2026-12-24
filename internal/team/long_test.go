package team

import (
	"strings"
	"testing"
	"time"
)

func (f *workFx) long(action string, l *Long) error {
	f.t.Helper()
	f.reload()
	_, err := Apply(f.ctx, f.db, Change{Action: action, TeamID: f.team.ID, Revision: f.team.Revision, Name: f.team.Name, Handoff: f.team.Handoff, Long: l}, f.ok)
	f.reload()
	return err
}

// 写下长期目标就是长期团队；关键结果按顺序保存，读数保留到目标值改了为止；
// 删掉目标就不再是长期团队。
func TestLongGoal(t *testing.T) {
	f := newWorkFx(t)
	if f.team.Long != nil {
		t.Fatalf("a new team has a goal %+v", f.team.Long)
	}
	l := DefaultLong("骑牛记线上稳定：出问题当天发现")
	l.KRs = []KR{{Name: "接口错误率", Op: "<", Target: 0.1, Unit: "%"}, {Name: "闪退率", Op: "<", Target: 0.2, Unit: "%"}}
	if err := f.long("edit", &l); err != nil {
		t.Fatal(err)
	}
	got := f.team.Long
	if got == nil || got.Goal != l.Goal || len(got.KRs) != 2 || got.KRs[0].Name != "接口错误率" || got.KRs[1].Value != nil || got.Daily != 540 || got.WeekDay != 1 || !got.Night {
		t.Fatalf("saved %+v", got)
	}
	// A reading the member took (filled in by the checks later).
	if _, err := f.db.Exec("UPDATE team_kr SET value=0.31,read_at=1,note='鸿蒙 Mate 60' WHERE id=?", got.KRs[1].ID); err != nil {
		t.Fatal(err)
	}
	f.reload()
	if k := f.team.Long.KRs[1]; k.Value == nil || *k.Value != 0.31 || !k.Over() || f.team.Long.KRs[0].Over() {
		t.Fatalf("reading %+v", k)
	}
	// Reorder, rename one, add one: the reading stays with its key result.
	keep := *f.team.Long
	keep.KRs = []KR{keep.KRs[1], {ID: keep.KRs[0].ID, Name: "错误率", Op: "<", Target: 0.1, Unit: "%"}, {Name: "P95 延迟", Op: "<", Target: 600, Unit: "ms"}}
	if err := f.long("edit", &keep); err != nil {
		t.Fatal(err)
	}
	ks := f.team.Long.KRs
	if len(ks) != 3 || ks[0].Name != "闪退率" || ks[0].Value == nil || ks[0].Note != "鸿蒙 Mate 60" || ks[1].Name != "错误率" || ks[2].Value != nil {
		t.Fatalf("reordered %+v", ks)
	}
	// A new target drops the old reading; a removed key result is gone.
	keep = *f.team.Long
	keep.KRs = []KR{{ID: ks[0].ID, Name: "闪退率", Op: "<", Target: 0.3, Unit: "%"}}
	if err := f.long("edit", &keep); err != nil {
		t.Fatal(err)
	}
	if ks := f.team.Long.KRs; len(ks) != 1 || ks[0].Value != nil || ks[0].Note != "" {
		t.Fatalf("new target %+v", ks)
	}
	// 暂停 from the team's page: the goal alone, no name needed.
	keep = *f.team.Long
	keep.Paused = true
	if _, err := Apply(f.ctx, f.db, Change{Action: "long", TeamID: f.team.ID, Revision: f.team.Revision, Long: &keep}, f.ok); err != nil {
		t.Fatal(err)
	}
	f.reload()
	if !f.team.Long.Paused {
		t.Fatal("not paused")
	}
	// An edit without long leaves it; an empty goal removes it.
	if err := f.long("edit", nil); err != nil || f.team.Long == nil {
		t.Fatalf("edit without long %v %+v", err, f.team.Long)
	}
	if err := f.long("edit", &Long{Daily: -1, WeekDay: -1}); err != nil || f.team.Long != nil {
		t.Fatalf("removed %v %+v", err, f.team.Long)
	}
	var n int
	if err := f.db.QueryRow("SELECT COUNT(*) FROM team_kr").Scan(&n); err != nil || n != 0 {
		t.Fatalf("key results left %d %v", n, err)
	}
}

func TestLongGoalChecks(t *testing.T) {
	f := newWorkFx(t)
	bad := map[string]Long{
		"请先写下长期目标":      {KRs: []KR{{Name: "a", Op: "<"}}},
		"最多 8 项":        {Goal: "g", KRs: make([]KR, 9)},
		"重复了":           {Goal: "g", KRs: []KR{{Name: "闪退率", Op: "<"}, {Name: "闪退率", Op: ">"}}},
		"请选择比较方式":       {Goal: "g", KRs: []KR{{Name: "闪退率", Op: "=="}}},
		"名称请填":          {Goal: "g", KRs: []KR{{Name: " ", Op: "<"}}},
		"单位最多":          {Goal: "g", KRs: []KR{{Name: "x", Op: "<", Unit: "一二三四五六七八九"}}},
		"请重新选择检查时间":     {Goal: "g", Daily: 1440},
		"长期目标最多 200 个字": {Goal: strings.Repeat("长", 201)},
	}
	for want, l := range bad {
		l := l
		if err := f.long("edit", &l); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
	}
	if f.team.Long != nil {
		t.Fatalf("a refused goal was saved %+v", f.team.Long)
	}
	// A team deleted takes its goal with it.
	l := DefaultLong("g")
	l.KRs = []KR{{Name: "x", Op: "<", Target: 1}}
	if err := f.long("edit", &l); err != nil {
		t.Fatal(err)
	}
	if _, err := Apply(f.ctx, f.db, Change{Action: "delete", TeamID: f.team.ID, Revision: f.team.Revision}, f.ok); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := f.db.QueryRow("SELECT (SELECT COUNT(*) FROM team_goal)+(SELECT COUNT(*) FROM team_kr)").Scan(&n); err != nil || n != 0 {
		t.Fatalf("left behind %d %v", n, err)
	}
}

// 下一次检查：每日和每周哪个先到用哪个，同一时刻算每日；暂停、都关掉就没有。
func TestLongNextCheck(t *testing.T) {
	loc := time.FixedZone("CST", 8*3600)
	at := func(d, h, m int) time.Time { return time.Date(2026, 12, d, h, m, 0, 0, loc) } // 12-21 is a Monday
	l := DefaultLong("g")
	cases := []struct {
		now  time.Time
		want time.Time
		kind string
	}{
		{at(21, 8, 0), at(21, 9, 0), "daily"},
		{at(21, 9, 0), at(21, 9, 5), "weekly"}, // exactly 09:00 is past
		{at(21, 9, 5), at(22, 9, 0), "daily"},
		{at(27, 23, 0), at(28, 9, 0), "daily"},
	}
	for _, c := range cases {
		if got, kind := l.NextCheck(c.now); !got.Equal(c.want) || kind != c.kind {
			t.Errorf("%v: %v %s", c.now, got, kind)
		}
	}
	w := l
	w.Daily = -1
	if got, kind := w.NextCheck(at(21, 9, 6)); !got.Equal(at(28, 9, 5)) || kind != "weekly" {
		t.Errorf("weekly only %v %s", got, kind)
	}
	w.WeekDay = -1
	if _, kind := w.NextCheck(at(21, 0, 0)); kind != "" {
		t.Errorf("none set %s", kind)
	}
	p := l
	p.Paused = true
	if _, kind := p.NextCheck(at(21, 0, 0)); kind != "" {
		t.Errorf("paused %s", kind)
	}
	// Same minute for both: the daily check carries the summary.
	s := l
	s.WeekAt = 540
	if _, kind := s.NextCheck(at(21, 8, 0)); kind != "daily" {
		t.Errorf("tie %s", kind)
	}
}

func TestKROver(t *testing.T) {
	v := func(x float64) *float64 { return &x }
	for _, c := range []struct {
		op          string
		target, val float64
		over        bool
	}{{"<", 0.2, 0.2, true}, {"<", 0.2, 0.1, false}, {"<=", 0.2, 0.2, false}, {">", 99, 99.9, false}, {">", 99, 99, true}, {">=", 99, 99, false}} {
		if k := (KR{Op: c.op, Target: c.target, Value: v(c.val)}); k.Over() != c.over {
			t.Errorf("%v %s %v: %v", c.val, c.op, c.target, k.Over())
		}
	}
	if (KR{Op: "<", Target: 1}).Over() {
		t.Error("an unread key result is over")
	}
}
