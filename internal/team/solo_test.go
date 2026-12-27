package team

import (
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// soloFx is a 一个人干 need delivered by the developer, with the project's
// exports and a release program like newRelFx's.
func soloFx(t *testing.T) (*needFx, int64) {
	t.Helper()
	n := newNeedFx(t, false)
	base := synthTar(t, filepath.Join(n.env.Places.Home, "outside"))
	release := withFile(t, base, "src/invite.go", "package export // V1\n")
	n.env.Export = func(_ context.Context, commit string, w io.Writer) error {
		switch commit {
		case pickCommit:
			_, err := w.Write(base)
			return err
		case releaseCommit:
			_, err := w.Write(release)
			return err
		}
		return fmt.Errorf("unexpected commit %s", commit)
	}
	n.env.Isolation = func(context.Context, Member) string { return "" }
	prog := fakeProgram(t, basePlatform())
	if _, err := SetReleaseConfig(n.ctx, n.db, n.env, n.team.ID, prog, []ReleaseEnv{{"生产环境", true}, {"预发环境", false}}); err != nil {
		t.Fatal(err)
	}
	n.env.ReleaseTimeout = 3 * time.Second
	id := n.need("设置页的字号改成跟随系统", func(in *NeedIntake) { in.Flow = NeedSolo; in.MemberID = n.dev.ID })
	return n, id
}

// 一个人干（v25 15a）：交给研发成员，不出设计稿，交接写明没有单独验收、自测
// 要做全；研发做完不交给测试，停在「等你体验」；自测有失败的一版不能通过；
// 你通过后不招验收、不建测试步骤，评估由研发自测算出，写明没有单独验收；
// 之后按已有的发布流程合进 main。
func TestSoloFlow(t *testing.T) {
	n, id := soloFx(t)
	w := n.state(id, "ready")
	if w.NeedFlow != NeedSolo || w.Step.Kind != StepDevelop || w.Step.MemberID != n.dev.ID || w.Source != "一个人干" {
		t.Fatalf("solo %+v %+v", w, w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if s := string(src); !strings.Contains(s, "没有单独验收") || strings.Contains(s, "批准的设计报告") || !strings.Contains(s, "做到用户说的") {
		t.Fatalf("dev source:\n%s", s)
	}
	pkg, _ := os.ReadFile(filepath.Join(n.env.Handoff, packageOf(w)))
	if s := string(pkg); !strings.Contains(s, "研发任务包 · "+Code(id)+" · 一个人干") || !strings.Contains(s, "自测要做全") {
		t.Fatalf("dev package:\n%s", s)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil || !strings.Contains(j.Prompt, "没有单独验收") {
		t.Fatalf("prepare %+v %q %v", j, problem, err)
	}
	// Version 1: done, but one self-test failed. It waits for the owner and
	// cannot be passed.
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	failed := strings.Replace(devText(1, "字号跟随系统"), "| 邀请链接过期 | 未验证 |", "| 邀请链接过期 | 失败 |", 1)
	n.deliver(id, failed, "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	if n.steps(id, StepTest) != 0 || w.Label != "等你体验" || w.Assessment != nil {
		t.Fatalf("version 1 went on: %q %+v", w.Label, w.Assessment)
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "approve", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "自测里有失败") {
		t.Fatalf("passed a failed self-test: %v", err)
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "redesign", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "没有设计稿可改") {
		t.Fatalf("redesigned a solo need: %v", err)
	}
	n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: "过期那项修好再交"})
	w = n.state(id, "ready")
	n.deliver(id, devText(2, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	if n.steps(id, StepTest) != 0 || w.Step.Round != 2 {
		t.Fatalf("version 2 went to a tester: %+v", w.Step)
	}
	card, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil || !strings.Contains(card.Body, "按「一个人干」走") || !strings.Contains(card.Body, "没有单独验收") || strings.Contains(card.Body, "质量成员") || strings.Contains(card.Body, "送测") {
		t.Fatalf("product card %v\n%s", err, card.Body)
	}
	// The owner passes version 2: no tester, the assessment is the
	// developer's self-test, said plainly.
	d := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "approve"})
	if !d.Done || !strings.Contains(d.Text, "一个人干") || !strings.Contains(d.Text, "没有单独验收") {
		t.Fatalf("pass %+v", d)
	}
	w = n.state(id, "pending")
	a := w.Assessment
	if n.steps(id, StepTest) != 0 || w.Step.Kind != StepDevelop || a == nil || a.Verdict != "release" || w.Label != "评估完成" {
		t.Fatalf("after pass %q %+v", w.Label, a)
	}
	if !strings.Contains(a.Head, "没有单独验收") || a.Total != 3 || a.Measured != 1 || len(a.Missing) != 2 || a.Step != w.Step.ID || a.Target == "" || a.Target != a.Experienced {
		t.Fatalf("assessment %+v", a)
	}
	if !strings.Contains(strings.Join(a.Uncovered, "、"), "独立验收") || !a.Checks[0].Self {
		t.Fatalf("uncovered %v checks %+v", a.Uncovered, a.Checks)
	}
	if again := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "approve"}); again.Done || !strings.Contains(again.Text, "没有再做") {
		t.Fatalf("passed twice %+v", again)
	}
	// The release goes as after a test loop: a commit with exactly this
	// version's changes, approved by the owner, merged.
	if w.ReleaseProblem != "" {
		t.Fatalf("release problem %q", w.ReleaseProblem)
	}
	p, err := PlanRelease(n.ctx, n.db, n.env, n.team.ID, PlanIn{Task: id, Commit: releaseCommit, Env: "生产环境", Request: n.request()})
	if err != nil || p.Release == nil || p.Release.Plan.Commit != releaseCommit {
		t.Fatalf("plan %+v %v", p, err)
	}
	f := &relFx{needFx: n, id: id}
	if ok := f.approve(p.Release); !ok.Done {
		t.Fatalf("approve release %+v", ok)
	}
	if r := f.run(p.Release.ID); r.State != "live" {
		t.Fatalf("release %+v", r)
	}
	if w = n.get(id); w.Label != "已上线" {
		t.Fatalf("after release %q %q", w.State, w.Label)
	}
	// A commit with other changes is not this version.
	n2, id2 := soloFx(t)
	w2 := n2.state(id2, "ready")
	os.WriteFile(filepath.Join(w2.Snapshot, "src", "invite.go"), []byte("package export // V1 and more\n"), 0o600)
	n2.deliver(id2, devText(1, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w2 = n2.state(id2, "pending")
	n2.decideProduct(id2, Decide{Step: w2.Step.ID, Kind: "approve"})
	if p, err := PlanRelease(n2.ctx, n2.db, n2.env, n2.team.ID, PlanIn{Task: id2, Commit: releaseCommit, Env: "生产环境", Request: n2.request()}); err != nil || p.Release != nil || len(p.Diff) == 0 {
		t.Fatalf("planned a different commit %+v %v", p, err)
	}
}

// 一个人干，「发布前要我看」关着：你通过后自动找到一致的提交合进 main；副本在
// 你看过之后改了就暂缓，不合。
func TestSoloAutoRelease(t *testing.T) {
	n, id := soloFx(t)
	_, _ = n.db.Exec("UPDATE ai_team SET gate_release=0 WHERE id=?", n.team.ID)
	n.env.Heads = func(context.Context, int) ([]string, error) { return []string{releaseCommit}, nil }
	w := n.state(id, "ready")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n.deliver(id, devText(1, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	d := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "approve"})
	if !d.Done || !strings.Contains(d.Text, "自动合进 main") {
		t.Fatalf("auto release %+v", d)
	}
	// Changed after the owner looked: held, nothing merged.
	n2, id2 := soloFx(t)
	_, _ = n2.db.Exec("UPDATE ai_team SET gate_release=0 WHERE id=?", n2.team.ID)
	n2.env.Heads = n.env.Heads
	w2 := n2.state(id2, "ready")
	os.WriteFile(filepath.Join(w2.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n2.deliver(id2, devText(1, "字号跟随系统"), "01-members.png", "02-invite.png", "03-flow.avi")
	w2 = n2.state(id2, "pending")
	snap := w2.Products[0].Copy
	n2.env.Heads = func(context.Context, int) ([]string, error) {
		return nil, fmt.Errorf("not now")
	}
	n2.decideProduct(id2, Decide{Step: w2.Step.ID, Kind: "approve"})
	os.WriteFile(filepath.Join(snap, "src", "invite.go"), []byte("package export // changed later\n"), 0o600)
	w2 = n2.state(id2, "pending")
	if a := w2.Assessment; a == nil || a.Verdict != "hold" || !strings.Contains(a.Head, "看过之后改过") {
		t.Fatalf("changed copy not held %+v", a)
	}
}

// 你换过的会记住：同一个团队最近两次按字挑成小改动的活都换成了新功能，团队就
// 记下「小改动 → 新功能」；中间有一次没换，就不记；别的团队不受影响；认不出
// 的挑法不记。
func TestFlowPrefs(t *testing.T) {
	n := newNeedFx(t, false)
	give := func(goal, guess, flow string) {
		t.Helper()
		member := n.dev.ID
		if flow == NeedFeature {
			member = n.product.ID
		}
		n.need(goal, func(in *NeedIntake) { in.Flow, in.Guess, in.MemberID = flow, guess, member })
	}
	prefs := func() map[string]string {
		t.Helper()
		ts, err := List(n.ctx, n.db)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range ts {
			if x.ID == n.team.ID {
				return x.FlowPrefs
			}
		}
		return nil
	}
	give("首页的字改大一点", NeedSmall, NeedFeature)
	if p := prefs(); len(p) != 0 {
		t.Fatalf("one change remembered %v", p)
	}
	give("设置页加个开关", NeedSmall, NeedFeature)
	if p := prefs(); p[NeedSmall] != NeedFeature || len(p) != 1 {
		t.Fatalf("two changes not remembered %v", p)
	}
	give("登录页按钮挪一下", NeedSmall, NeedSmall)
	if p := prefs(); len(p) != 0 {
		t.Fatalf("kept after the owner did not change it %v", p)
	}
	give("报错页的文案", "solo", NeedSolo)
	give("关于页的文案", "x", NeedSolo)
	var guess string
	n.db.QueryRow("SELECT need_guess FROM team_task ORDER BY id DESC LIMIT 1").Scan(&guess)
	if p := prefs(); len(p) != 0 || guess != "" {
		t.Fatalf("odd guesses kept %v %q", p, guess)
	}
}

// 忘掉学到的流程偏好：忘掉之后只有之后换的才算，之前的活留着不动；
// 两次换同一种才会再记下来。
func TestForgetPrefs(t *testing.T) {
	n := newNeedFx(t, false)
	give := func(goal string) {
		t.Helper()
		n.need(goal, func(in *NeedIntake) { in.Flow, in.Guess, in.MemberID = NeedFeature, NeedSmall, n.product.ID })
	}
	prefs := func() map[string]string {
		t.Helper()
		ts, err := List(n.ctx, n.db)
		if err != nil {
			t.Fatal(err)
		}
		for _, x := range ts {
			if x.ID == n.team.ID {
				return x.FlowPrefs
			}
		}
		return nil
	}
	give("首页的字改大一点")
	give("设置页加个开关")
	if p := prefs(); p[NeedSmall] != NeedFeature {
		t.Fatalf("not remembered %v", p)
	}
	if err := ForgetPrefs(n.ctx, n.db, n.team.ID); err != nil {
		t.Fatal(err)
	}
	if p := prefs(); len(p) != 0 {
		t.Fatalf("still remembered %v", p)
	}
	give("登录页按钮挪一下")
	if p := prefs(); len(p) != 0 {
		t.Fatalf("one change after forgetting remembered %v", p)
	}
	give("关于页的文案")
	if p := prefs(); p[NeedSmall] != NeedFeature {
		t.Fatalf("two changes after forgetting not remembered %v", p)
	}
	var tasks int
	n.db.QueryRow("SELECT COUNT(*) FROM team_task WHERE need_guess<>''").Scan(&tasks)
	if tasks != 4 {
		t.Fatalf("tasks changed: %d", tasks)
	}
	if err := ForgetPrefs(n.ctx, n.db, 999999); err == nil {
		t.Fatal("forgot a team that is not there")
	}
}
