package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// 约定 12 的文案：没有标注时新版卡写「回应你的修改意见」，有标注时写条数；测
// 试结果卡分开写这一步的用量和整件需求的累计，统计不到的工具照实写。

func TestCopyNewVersionWithoutMarks(t *testing.T) {
	for _, marks := range []int{0, 1} {
		n := newNeedFx(t, false)
		id, w := n.delivered("加一个邀请家人的入口")
		v1 := w.Products[0]
		if marks > 0 {
			if _, err := n.mark(id, MarkIn{Step: v1.Step, Path: v1.Media[1].File, Shapes: []Shape{{Kind: "box", X1: 0.1, Y1: 0.1, X2: 0.4, Y2: 0.4}}, Text: "标题改成「家人」"}); err != nil {
				t.Fatal(err)
			}
		}
		if r := n.decideProduct(id, Decide{Step: v1.Step, Kind: "revise", Text: "整体再紧凑一点"}); !r.Done {
			t.Fatalf("revise %+v", r)
		}
		w = n.state(id, "ready")
		os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V2\n"), 0o600)
		n.deliver(id, devText(2, "整体更紧凑"), "01-members.png", "02-invite.png", "03-flow.avi")
		n.state(id, "pending")
		c, err := ProductCard(n.ctx, n.db, n.env, id)
		if err != nil {
			t.Fatal(err)
		}
		want, not := "回应你的修改意见。", "条标注反馈"
		if marks > 0 {
			want, not = "回应你对第 1 版的 1 条标注反馈。", "回应你的修改意见"
		}
		if !strings.Contains(c.Body, want) || strings.Contains(c.Body, not) || strings.Contains(c.Body, " 0 条") {
			t.Fatalf("marks %d: card\n%s", marks, c.Body)
		}
	}
}

func TestCopyResultCardCredits(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.tested("加一个邀请家人的入口")
	var attempt int64
	n.db.QueryRow("SELECT MAX(a.id) FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=?", id).Scan(&attempt)
	at := n.env.Now().UnixMilli()
	// The development step used 5, this test step 3.25.
	n.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,credits) VALUES(?,?,?,'kiro','d1','kiro:d1','/x',0,'ended',?,5)`, id, attempt, n.dev.ID, at)
	n.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at,credits) VALUES(?,?,?,'kiro','s1','kiro:s1','/x',0,'ended',?,3.25)`, id, attempt, n.qa.ID, at)
	n.deliver(id, loopReport("通过", rows("实测通过", "实测通过", "实测通过", "实测通过"), nil, nil, nil))
	n.state(id, "pending")
	c, err := ResultCard(n.ctx, n.db, n.env, id)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(c.Body, "这一步用了 3.25 credits，整件需求累计 8.25 credits") {
		t.Fatalf("footer\n%s", c.Body)
	}
	// A tool that reports no use: said so, no number made up.
	n.db.Exec(`UPDATE team_run SET tool='codex', credits=0 WHERE task_id=?`, id)
	c, _ = ResultCard(n.ctx, n.db, n.env, id)
	if !strings.Contains(c.Body, "用量统计不到") || strings.Contains(c.Body, "credits") {
		t.Fatalf("no-use footer\n%s", c.Body)
	}
}
