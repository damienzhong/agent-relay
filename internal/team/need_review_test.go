package team

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// approved delivers designV1 (two screens), approves it in the console and
// returns the task, ready for the developer's dispatch.
func (n *needFx) approved(goal string) (int64, *Work) {
	n.t.Helper()
	id := n.need(goal)
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	return id, n.state(id, "ready")
}

// P2.3.2 全局测试：批准之后、派发之前，批准的那一版（报告或设计稿）被替换，
// 研发不能再按它开始：Prepare 是派发前的最后一道核对，包是批准时生成的，
// 不能代替它。
func TestNeedDispatchRechecksApprovedDesign(t *testing.T) {
	for _, c := range []struct {
		name   string
		tamper func(n *needFx, w *Work)
		want   string
	}{
		{"screen replaced", func(n *needFx, w *Work) {
			os.WriteFile(filepath.Join(n.env.Handoff, "agentrelay", Code(w.ID), "design-v1", "02-invite.png"), []byte("换过的图"), 0o600)
		}, "邀请权限"},
		{"screen removed", func(n *needFx, w *Work) {
			os.Remove(filepath.Join(n.env.Handoff, "agentrelay", Code(w.ID), "design-v1", "01-members.png"))
		}, "成员页入口"},
		{"report changed", func(n *needFx, w *Work) {
			p := filepath.Join(n.env.Handoff, "agentrelay", Code(w.ID), "design-v1", "report.md")
			b, err := os.ReadFile(p)
			if err != nil {
				// the report's name is the package's: find it through the step's report path.
				d := n.get(w.ID).Designs[0]
				p = d.Path
				if b, err = os.ReadFile(p); err != nil {
					n.t.Fatal(err)
				}
			}
			os.WriteFile(p, append(b, []byte("\n- 研发顺手把推送也做了\n")...), 0o600)
		}, "改过"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newNeedFx(t, false)
			id, w := n.approved("加一个邀请家人的入口")
			if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem != "" || j == nil {
				t.Fatalf("untouched: %+v %q %v", j, problem, err)
			}
			c.tamper(n, w)
			j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
			if err != nil {
				t.Fatal(err)
			}
			if problem == "" || !strings.Contains(problem, c.want) {
				t.Fatalf("dispatched from a design that changed after the approval: job=%v problem=%q", j != nil && j.Prompt != "", problem)
			}
		})
	}
}

// develops counts the develop steps, decisions and attempts of a need.
func (n *needFx) counts(id int64) (develop, decisions, attempts int) {
	n.t.Helper()
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind='develop'", id).Scan(&develop)
	n.db.QueryRow("SELECT COUNT(*) FROM team_decision WHERE task_id=?", id).Scan(&decisions)
	n.db.QueryRow("SELECT COUNT(*) FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=? AND s.kind='develop'", id).Scan(&attempts)
	return
}

// 取消、结束、暂停之后，旧的批准回执（同一请求、另一个渠道、另一个请求）
// 都不能再创建研发，也不能让任务回到可派发。
func TestNeedApprovalAfterTheNeedLeft(t *testing.T) {
	for _, c := range []struct {
		name string
		stop func(n *needFx, id int64)
	}{
		{"cancelled", func(n *needFx, id int64) {
			if err := n.act(id, "cancel"); err != nil {
				t.Fatal(err)
			}
		}},
		{"closed", func(n *needFx, id int64) {
			if err := n.act(id, "close"); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(c.name+" before approving", func(t *testing.T) {
			n := newNeedFx(t, false)
			id := n.need("加一个邀请家人的入口")
			n.deliver(id, designV1, "01-members.png", "02-invite.png")
			w := n.state(id, "pending")
			c.stop(n, id)
			for _, ch := range []string{"console", "lark", "dingtalk"} {
				r, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Designs[0].Step, Kind: "approve", Channel: ch, Request: n.request()})
				if err != nil || r.Done {
					t.Fatalf("%s: decided %+v %v", ch, r, err)
				}
				if _, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, "approve-v1", n.request()); err != nil || strings.Contains(text, "交给") {
					t.Fatalf("phone: %q %v", text, err)
				}
			}
			if dev, dec, att := n.counts(id); dev+dec+att != 0 {
				t.Fatalf("develop %d decisions %d attempts %d", dev, dec, att)
			}
			if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
				t.Fatalf("ready %v", ids)
			}
		})
	}
	t.Run("cancelled after approving", func(t *testing.T) {
		n := newNeedFx(t, false)
		id, w := n.approved("加一个邀请家人的入口")
		step := n.get(id).Designs[0].Step
		if err := n.act(id, "cancel"); err != nil {
			t.Fatal(err)
		}
		if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
			t.Fatalf("a cancelled develop step is ready: %v", ids)
		}
		if j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0); j != nil {
			t.Fatal("a cancelled task is prepared for dispatch")
		}
		for _, ch := range []string{"console", "lark", "dingtalk"} {
			r, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: step, Kind: "approve", Channel: ch, Request: n.request()})
			if err != nil || r.Done {
				t.Fatalf("%s: %+v %v", ch, r, err)
			}
		}
		if dev, dec, att := n.counts(id); dev != 1 || dec != 1 || att != 1 {
			t.Fatalf("develop %d decisions %d attempts %d", dev, dec, att)
		}
		_ = w
	})
}

// 创建需求时没有要求 IDE 可见，批准之前团队改成了要求 IDE 可见：研发的尝试
// 必须是手动的，后台启动次数为零。
func TestNeedVisibleAfterCreation(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	if _, err := n.db.Exec("UPDATE ai_team SET ide_visible=1 WHERE id=?", n.team.ID); err != nil {
		t.Fatal(err)
	}
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Attempt.Mode != "manual" || w.Instruction == "" {
		t.Fatalf("develop %+v", w.Step.Attempt)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("ready for the background: %v", ids)
	}
	if j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0); j != nil {
		t.Fatal("prepared for the background")
	}
}

// 没有研发成员、研发成员不可用、读不到 git：批准失败，什么都没写入，设计稿
// 仍然在等你；之后补好再批准只有一份研发。
func TestNeedApproveBlocked(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	step := w.Designs[0].Step
	head := n.env.Head
	memberOK := n.env.Member
	check := func(what, want string) {
		t.Helper()
		_, err := DecideDesign(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: step, Kind: "approve", Request: n.request()})
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Fatalf("%s: %v", what, err)
		}
		if dev, dec, att := n.counts(id); dev+dec+att != 0 {
			t.Fatalf("%s: develop %d decisions %d attempts %d", what, dev, dec, att)
		}
		n.state(id, "pending")
	}
	n.env.Head = nil
	check("no git", "git")
	n.env.Head = func(context.Context) (string, error) { return "HEAD", nil }
	check("not a commit", "提交")
	n.env.Head = head
	n.env.Member = func(context.Context, Member) string { return "Codex 没有登录" }
	check("member unusable", "Codex 没有登录")
	n.env.Member = memberOK
	if _, err := n.db.Exec("DELETE FROM team_member WHERE id=?", n.dev.ID); err != nil {
		t.Fatal(err)
	}
	check("no dev", "没有研发成员")
}

// 批准时导出独立副本失败：批准已经记下（一份），任务停在待核对并写明原因，
// 没有可派发的东西；换一次尝试成功后仍然只有一个研发步骤。
func TestNeedExportFailsAtApproval(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	export := n.env.Export
	n.env.Export = func(context.Context, string, io.Writer) error { return errors.New("git 坏了") }
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	w = n.state(id, "review")
	if !strings.Contains(w.Reason, "git 坏了") {
		t.Fatalf("reason %q", w.Reason)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("ready %v", ids)
	}
	if dev, dec, _ := n.counts(id); dev != 1 || dec != 1 {
		t.Fatalf("develop %d decisions %d", dev, dec)
	}
	// Approving again (another channel) does not make another one.
	if r := n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve", Channel: "lark"}); r.Done {
		t.Fatalf("again %+v", r)
	}
	n.env.Export = export
	if err := n.act(id, "recheck"); err != nil {
		t.Fatal(err)
	}
	w = n.state(id, "ready")
	if dev, dec, _ := n.counts(id); dev != 1 || dec != 1 || w.Snapshot == "" {
		t.Fatalf("develop %d decisions %d copy %q", dev, dec, w.Snapshot)
	}
}

// 空闲时零调用：等你审核、等你回答、等你体验、已取消、已结束的需求都不在
// 可派发的列表里，不管唤醒多少次。
func TestNeedIdleIsNeverReady(t *testing.T) {
	n := newNeedFx(t, false)
	a := n.need("需求甲")
	n.deliver(a, designV1, "01-members.png", "02-invite.png") // waiting for the owner's review
	b := n.need("需求乙")
	n.deliver(b, "结论：需要你决定\n\n## 需要你决定\n### 默认权限？\n- 仅查看（推荐）：安全。\n- 可记账：方便。\n") // waiting for answers
	c, w := n.approved("需求丙")
	if err := os.WriteFile(filepath.Join(w.Snapshot, "x.go"), []byte("package x\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(c, "结论：已完成\n\n## 改动摘要\n- x\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 实测通过 | 点了 |\n") // waiting for the experience
	n.state(c, "pending")
	for i := 0; i < 3; i++ {
		if ids, err := Ready(n.ctx, n.db); err != nil || len(ids) != 0 {
			t.Fatalf("ready %v %v", ids, err)
		}
		for _, id := range []int64{a, b, c} {
			if j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0); j != nil {
				t.Fatalf("%s is prepared for dispatch while it waits for the owner", Code(id))
			}
		}
	}
}

// 材料替换：需求带的附件在创建后被换掉，设计和研发的派发前核对都要发现，
// 不能把换过的文件当成主人交的材料交出去。
func TestNeedMaterialReplaced(t *testing.T) {
	n := newNeedFx(t, false)
	req := n.request()
	rel, sum, err := SaveUpload(n.ctx, n.db, n.env, n.team.ID, 0, req, "参考.png", []byte("PNG 参考图"))
	if err != nil {
		t.Fatal(err)
	}
	id := n.need("加一个邀请家人的入口", func(in *NeedIntake) {
		in.Request = req
		in.Materials = []Material{{Path: rel, SHA: sum, Size: int64(len("PNG 参考图"))}}
	})
	if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem != "" || j == nil {
		t.Fatalf("untouched %v %q %v", j, problem, err)
	}
	path := filepath.Join(n.env.Handoff, rel)
	if err := os.WriteFile(path, []byte("PNG 换过的图"), 0o600); err != nil {
		t.Fatal(err)
	}
	if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem == "" || !strings.Contains(problem, "参考.png") {
		t.Fatalf("a design step is dispatched with a replaced attachment: %v %q %v", j != nil, problem, err)
	}
	// As delivered again: it runs, and the developer's step checks it too.
	os.WriteFile(path, []byte("PNG 参考图"), 0o600)
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "approve"})
	n.state(id, "ready")
	if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem != "" || j == nil {
		t.Fatalf("develop untouched %v %q %v", j, problem, err)
	}
	os.Remove(path)
	if j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || problem == "" || !strings.Contains(problem, "参考.png") {
		t.Fatalf("the developer is dispatched without the attachment: %v %q %v", j != nil, problem, err)
	}
}

// 换人：批准之后、派发之前研发成员换了工具或被移除：不派发，写明原因，批准和
// 研发步骤都没有多出来一份。
func TestNeedDevChangedAfterApproval(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.approved("加一个邀请家人的入口")
	dev := n.dev
	dev.Tool = "claude"
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: dev}, n.ok); err != nil {
		t.Fatal(err)
	}
	// Saving the member pauses the task; nothing is dispatched from it.
	if w := n.state(id, "paused"); !strings.Contains(w.Reason, "研发成员换了 AI 工具") {
		t.Fatalf("paused %q", w.Reason)
	}
	if j, _, err := Prepare(n.ctx, n.db, n.env, id, 0); err != nil || j != nil {
		t.Fatalf("a paused develop step is dispatched: %v %v", j != nil, err)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("ready %v", ids)
	}
	if devs, dec, _ := n.counts(id); devs != 1 || dec != 1 {
		t.Fatalf("develop %d decisions %d", devs, dec)
	}
}
