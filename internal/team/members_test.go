package team

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"
)

type memFx struct {
	*needFx
	other  Team
	step   int
	tasks  int64
	at     time.Time
	posted []MemberProposal
}

// fixes: one need whose member did `kind` with tool, n versions or rounds.
func (f *memFx) work(teamID, member int64, kind, tool string, n int) int64 {
	f.t.Helper()
	f.tasks++
	task := 9000 + f.tasks
	if _, err := f.db.Exec(`INSERT INTO team_task(id,team_id,module_id,title,source,source_file,source_sha,version,version_kind,version_check,basis,round,flow,deliverables,dedupe,state,created_at,updated_at)
 VALUES(?,?,0,'t','需求','','','v','digest','pending','b',1,3,'[]',?,'closed',0,0)`, task, teamID, fmt.Sprint("d", task)); err != nil {
		f.t.Fatal(err)
	}
	for i := 0; i < n; i++ {
		f.step++
		r, err := f.db.Exec(`INSERT INTO team_step(task_id,kind,member_id,member,round,input_version,state) VALUES(?,?,?,?,?,?,'reported')`, task, kind, member, `{"model":"m1"}`, i+1, fmt.Sprint("in", f.step))
		if err != nil {
			f.t.Fatal(err)
		}
		step, _ := r.LastInsertId()
		r, _ = f.db.Exec("INSERT INTO team_attempt(step_id,n,mode,state,created_at) VALUES(?,1,'auto','reported',0)", step)
		att, _ := r.LastInsertId()
		at := f.at.UnixMilli()
		if _, err := f.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,started_at,ended_at,credits,outcome) VALUES(?,?,?,?,'','k','/x',1,'ended',?,?,?,1.5,'done')`,
			task, att, member, tool, at, at, at+30*60000); err != nil {
			f.t.Fatal(err)
		}
	}
	return task
}

func newMemFx(t *testing.T) *memFx {
	n := newNeedFx(t, false)
	f := &memFx{needFx: n, at: time.Now().Add(-48 * time.Hour)}
	if _, err := n.db.Exec("UPDATE team_member SET session_id='', own_session='kiro-old', tool='kiro', model='m1', per_task=5, daily=20 WHERE id=?", n.dev.ID); err != nil {
		t.Fatal(err)
	}
	r, err := n.db.Exec("INSERT INTO ai_team(name,project) VALUES('慧赢','/p/hy')")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	f.other = Team{ID: id, Name: "慧赢"}
	OnMemberProposal(func(_ context.Context, p MemberProposal) { f.posted = append(f.posted, p) })
	t.Cleanup(func() { OnMemberProposal(nil) })
	return f
}

// 成员表现：做了几步、返工、出问题、每步用时、额度；同一类活按工具比，最好的标出来。
func TestMembersOf(t *testing.T) {
	f := newMemFx(t)
	for i := 0; i < 3; i++ {
		f.work(f.team.ID, f.dev.ID, StepFix, "kiro", 3) // 3 rounds each
		f.work(f.other.ID, 777, StepFix, "codex", 1)
	}
	v, err := MembersOf(f.ctx, f.db, 0, 30, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	var dev *MemberStat
	for i := range v.Members {
		if v.Members[i].ID == f.dev.ID {
			dev = &v.Members[i]
		}
	}
	if dev == nil || dev.Steps != 9 || dev.Kind != StepFix || dev.Rework == nil || *dev.Rework != 3 || dev.Minutes != 30 || dev.Credits == nil || *dev.Credits != 1.5 {
		t.Fatalf("dev %+v", dev)
	}
	best := ""
	for _, k := range v.Kinds {
		if k.Best {
			best = k.Tool + "@" + k.Team
		}
	}
	if best != "codex@慧赢" {
		t.Fatalf("kinds %+v", v.Kinds)
	}
}

// 分工提议：差 1 轮以上且差一半以上、两边各 3 个需求才提；换：手上没活就换，旧会话记下；换回去恢复；不换 30 天内不再提。
func TestMemberProposal(t *testing.T) {
	f := newMemFx(t)
	for i := 0; i < 2; i++ {
		f.work(f.team.ID, f.dev.ID, StepFix, "kiro", 3)
		f.work(f.other.ID, 777, StepFix, "codex", 1)
	}
	now := time.Now()
	if err := ProposeMembers(f.ctx, f.db, now); err != nil || len(f.posted) != 0 {
		t.Fatalf("proposed with 2 needs: %+v %v", f.posted, err)
	}
	f.work(f.team.ID, f.dev.ID, StepFix, "kiro", 3)
	f.work(f.other.ID, 777, StepFix, "codex", 1)
	if err := ProposeMembers(f.ctx, f.db, now); err != nil || len(f.posted) != 1 {
		t.Fatalf("no proposal: %+v %v", f.posted, err)
	}
	p := f.posted[0]
	if p.From != "kiro" || p.To != "codex" || p.FromV != 3 || p.ToV != 1 || p.ToTeam != "慧赢" || !strings.Contains(ProposalText(p), "换成 Codex") {
		t.Fatalf("proposal %+v", p)
	}
	ProposeMembers(f.ctx, f.db, now)
	if len(f.posted) != 1 {
		t.Fatal("proposed twice")
	}
	out, err := DecideMember(f.ctx, f.db, p.ID, "accept", "phone", now)
	if err != nil || !strings.Contains(out, "换好了") {
		t.Fatalf("%s %v", out, err)
	}
	var tool, own, model string
	var per int
	f.db.QueryRow("SELECT tool,own_session,model,per_task FROM team_member WHERE id=?", f.dev.ID).Scan(&tool, &own, &model, &per)
	if tool != "codex" || own != "" || model != "" || per != 0 {
		t.Fatalf("after %s %s %s %d", tool, own, model, per)
	}
	out, _ = DecideMember(f.ctx, f.db, p.ID, "revert", "console", now)
	f.db.QueryRow("SELECT tool,own_session,model,per_task FROM team_member WHERE id=?", f.dev.ID).Scan(&tool, &own, &model, &per)
	if !strings.Contains(out, "换回去了") || tool != "kiro" || own != "kiro-old" || model != "m1" || per != 5 {
		t.Fatalf("revert %s: %s %s %s %d", out, tool, own, model, per)
	}
	// Reverted within 30 days: not proposed again.
	ProposeMembers(f.ctx, f.db, now)
	if len(f.posted) != 1 {
		t.Fatal("proposed again after 换回去")
	}
}

// 手上有活时点「换」：先记下，做完再换。
func TestMemberProposalWaitsForWork(t *testing.T) {
	f := newMemFx(t)
	for i := 0; i < 3; i++ {
		f.work(f.team.ID, f.dev.ID, StepFix, "kiro", 3)
		f.work(f.other.ID, 777, StepFix, "codex", 1)
	}
	busy := f.work(f.team.ID, f.dev.ID, StepDevelop, "kiro", 1)
	f.db.Exec("UPDATE team_task SET state='running' WHERE id=?", busy)
	now := time.Now()
	ProposeMembers(f.ctx, f.db, now)
	if len(f.posted) != 1 {
		t.Fatalf("posted %+v", f.posted)
	}
	out, _ := DecideMember(f.ctx, f.db, f.posted[0].ID, "accept", "console", now)
	if !strings.Contains(out, "做完这件就换") {
		t.Fatal(out)
	}
	var tool string
	f.db.QueryRow("SELECT tool FROM team_member WHERE id=?", f.dev.ID).Scan(&tool)
	if tool != "kiro" {
		t.Fatal("changed while busy")
	}
	f.db.Exec("UPDATE team_task SET state='closed' WHERE id=?", busy)
	ProposeMembers(f.ctx, f.db, now)
	f.db.QueryRow("SELECT tool FROM team_member WHERE id=?", f.dev.ID).Scan(&tool)
	if tool != "codex" {
		t.Fatal("not changed once free")
	}
	if out, _ := DecideMember(f.ctx, f.db, f.posted[0].ID, "decline", "console", now); !strings.Contains(out, "换好了") {
		t.Fatalf("decline after applied: %s", out)
	}
}
