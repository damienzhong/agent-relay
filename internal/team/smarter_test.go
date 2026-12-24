package team

import (
	"encoding/json"
	"testing"
	"time"
)

func (n *needFx) retroAt(task int64, at time.Time, rework, asked int, hours, credits float64) {
	n.t.Helper()
	js, _ := json.Marshal(RetroStats{Rework: rework, Asked: asked, Hours: hours, Credits: credits})
	if _, err := n.db.Exec("INSERT INTO team_retro(task_id,team_id,state,stats,started_at) VALUES(?,?,'done',?,?)", task, n.team.ID, string(js), at.UnixMilli()); err != nil {
		n.t.Fatal(err)
	}
}

// 变聪明了吗：按周排，不到 3 个需求的周不画；前半段和后半段各够 3 个才比；没算出数的（迁移时跳过的）不算；规矩带上前后同一团队的返工各够 3 个才摆。
func TestSmarter(t *testing.T) {
	n := newNeedFx(t, false)
	now := time.Date(2026, 12, 24, 18, 0, 0, 0, time.Local) // Thursday
	thisMon := monday(now)
	task := int64(100)
	add := func(weeksAgo, count, rework, asked int) {
		for i := 0; i < count; i++ {
			task++
			n.retroAt(task, thisMon.AddDate(0, 0, -7*weeksAgo+1).Add(time.Duration(i)*time.Hour), rework, asked, 8, 2)
		}
	}
	add(7, 3, 4, 6) // the earliest week of 8
	add(5, 1, 4, 6) // a week with 1 need: no bar
	add(2, 2, 2, 3)
	add(0, 2, 2, 3)
	if _, err := n.db.Exec("INSERT INTO team_retro(task_id,team_id,state,stats,started_at) VALUES(999,?,'skipped','{}',?)", n.team.ID, now.UnixMilli()); err != nil {
		t.Fatal(err)
	}
	s, err := SmarterOf(n.ctx, n.db, 0, 8, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(s.Weeks) != 8 || s.Weeks[0].Start != thisMon.AddDate(0, 0, -49).UnixMilli() || s.Weeks[0].N != 3 || s.Weeks[0].Rework == nil || *s.Weeks[0].Rework != 4 {
		t.Fatalf("weeks %+v", s.Weeks[0])
	}
	if s.Weeks[2].N != 1 || s.Weeks[2].Rework != nil {
		t.Fatalf("thin week %+v", s.Weeks[2])
	}
	if s.Before == nil || s.Before.N != 4 || s.Recent == nil || s.Recent.N != 4 || s.Recent.Rework != 2 || s.Recent.Asked != 3 {
		t.Fatalf("halves %+v %+v", s.Before, s.Recent)
	}
	if s.Memory.Needs != 8 {
		t.Fatalf("needs %d", s.Memory.Needs)
	}
	// Another team only: nothing of this one.
	if o, _ := SmarterOf(n.ctx, n.db, n.team.ID+99, 8, now); o.Recent != nil || o.Memory.Needs != 0 {
		t.Fatalf("other team %+v", o)
	}

	// A team rule first carried between the halves: rework before 4, after 2.
	r, _ := n.db.Exec("INSERT INTO memory(team_id,kind,text,norm,origin,state,source,uses,created_at,updated_at) VALUES(?,'rule','画稿前先查三端','x','confirmed','active','复盘',5,0,0)", n.team.ID)
	mid, _ := r.LastInsertId()
	n.db.Exec("INSERT INTO memory_receipt(what,ref,memory_id,at) VALUES('run',1,?,?)", mid, thisMon.AddDate(0, 0, -21).UnixMilli())
	n.db.Exec("INSERT INTO memory(team_id,kind,text,norm,origin,state,uses,created_at,updated_at) VALUES(0,'rule','不在生产上建账号','y','owner','active',9,0,0)")
	s, _ = SmarterOf(n.ctx, n.db, 0, 8, now)
	if len(s.Rules) != 2 || s.Rules[0].Team != "全局" || s.Rules[0].Before != nil || s.Rules[1].Before == nil || *s.Rules[1].Before != 4 || *s.Rules[1].After != 2 {
		t.Fatalf("rules %+v", s.Rules)
	}
	if s.Memory.Carried != 1 {
		t.Fatalf("carried %d", s.Memory.Carried)
	}
}
