package team

import (
	"archive/tar"
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The release of a need (P3) on synthetic data: a synthetic git export, a
// test identity and the fake release program (release_fake_test.go). Each
// test counts the program's real calls of every action.

const releaseCommit = "c0ffee11c0ffee0000000000000000000000ab12"

// relFx is a need whose latest assessment is 建议上线, with a release
// program configured (production and staging).
type relFx struct {
	*needFx
	id   int64
	prog string
	w    *Work
}

func basePlatform() fakePlatform {
	yes := true
	return fakePlatform{MainHead: pickCommit, Live: &Build{ID: "v1.7.2", Version: "v1.7.2", Commit: "36da8be0000000000000000000000000000000aa"},
		Build:    &Build{ID: "B-180", Version: "v1.8.0", Digest: "sha256:180", Commit: releaseCommit},
		Previous: &Build{ID: "v1.7.2", Version: "v1.7.2", Commit: "36da8be0000000000000000000000000000000aa"}, Compatible: &yes,
		Checks: []VerifyCheck{{"线上版本", "v1.8.0 与授权的提交一致", true}, {"邀请入口", "生产探针可打开邀请页面", true}, {"成员权限", "只读测试身份未获得记账权限", true}, {"记账服务", "5 分钟内错误率 0.1%，低于 1% 上限", true}}}
}

// withFile is tar data with one more regular file (or one replaced).
func withFile(t *testing.T, data []byte, name, body string) []byte {
	t.Helper()
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	tr := tar.NewReader(bytes.NewReader(data))
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		if h.Name == name {
			continue
		}
		b, _ := io.ReadAll(tr)
		tw.WriteHeader(h)
		tw.Write(b)
	}
	tw.WriteHeader(&tar.Header{Name: name, Mode: 0o644, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
	tw.Close()
	return out.Bytes()
}

func newRelFx(t *testing.T) *relFx {
	t.Helper()
	n := newNeedFx(t, false)
	base := synthTar(t, filepath.Join(n.env.Places.Home, "outside"))
	release := withFile(t, base, "src/invite.go", "package export // V1\n")
	other := withFile(t, base, "src/invite.go", "package export // V1 plus more\n")
	n.env.Export = func(_ context.Context, commit string, w io.Writer) error {
		switch commit {
		case pickCommit:
			_, err := w.Write(base)
			return err
		case releaseCommit:
			_, err := w.Write(release)
			return err
		case strings.Repeat("d", 40):
			_, err := w.Write(other)
			return err
		}
		return fmt.Errorf("unexpected commit %s", commit)
	}
	id, _ := n.tested("加一个邀请家人的入口")
	n.deliver(id, loopReport("通过", rows("实测通过", "实测通过", "实测通过", "实测通过"), nil, nil, nil))
	w := n.state(id, "pending")
	if w.Assessment == nil || w.Assessment.Verdict != "release" {
		t.Fatalf("not 建议上线 %+v", w.Assessment)
	}
	prog := fakeProgram(t, basePlatform())
	if _, err := SetReleaseConfig(n.ctx, n.db, n.env, n.team.ID, prog, []ReleaseEnv{{"生产环境", true}, {"预发环境", false}}); err != nil {
		t.Fatal(err)
	}
	n.env.ReleaseTimeout = 3 * time.Second
	return &relFx{needFx: n, id: id, prog: prog, w: w}
}

func (f *relFx) plan() *Release {
	f.t.Helper()
	p, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: releaseCommit, Env: "生产环境", Request: f.request()})
	if err != nil || p.Release == nil {
		f.t.Fatalf("plan %+v %v", p, err)
	}
	return p.Release
}

func (f *relFx) approve(r *Release) Decided {
	f.t.Helper()
	d, err := ApproveRelease(f.ctx, f.db, f.env, f.team.ID, Approve{Release: r.ID, Digest: r.Digest, Request: f.request(), Owner: true, Channel: "console"})
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

// run moves a release on as the runner does, until it waits.
func (f *relFx) run(id int64) *Release {
	f.t.Helper()
	for i := 0; i < 10; i++ {
		more, err := RunRelease(f.ctx, f.db, f.env, id)
		if err != nil {
			f.t.Fatal(err)
		}
		if !more {
			break
		}
	}
	r, err := releaseByID(f.ctx, f.db, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *relFx) rel(id int64) *Release {
	f.t.Helper()
	r, err := releaseByID(f.ctx, f.db, id)
	if err != nil {
		f.t.Fatal(err)
	}
	return r
}

func (f *relFx) act(id int64, kind string) Decided {
	f.t.Helper()
	d, err := ActRelease(f.ctx, f.db, f.env, f.team.ID, ReleaseAct{Release: id, Kind: kind, Request: f.request(), Owner: true, Channel: "console"})
	if err != nil {
		f.t.Fatal(err)
	}
	return d
}

func (f *relFx) model() int {
	var n int
	f.db.QueryRow("SELECT COUNT(*) FROM team_run WHERE task_id=? AND created_at>0", f.id).Scan(&n)
	return n
}

// 成功路径：计划列出全部内容；只有项目主人批准一次；合并 → 部署 → 验证各调用一
// 次，每步核对；三档都满足才「已上线」；授权用完后再点同一批准按钮不触发任何写动
// 作；请求带编号、环境和期望的前置状态；没有调用模型。
func TestReleaseSucceeds(t *testing.T) {
	f := newRelFx(t)
	runsBefore := f.model()
	r := f.plan()
	if r.State != "plan" || r.Label != "待你授权" || r.Plan.MainHead == "" || r.Plan.Live.ID != "v1.7.2" || r.Plan.Build.ID != "B-180" || r.Plan.Commit != releaseCommit ||
		r.Plan.Impact != "全部用户" || r.Plan.Verify == "" || r.Plan.Recover == "" || !r.Production || r.Expires-r.Created != PlanValid.Milliseconds() || len(r.Plan.Actions) != 3 {
		t.Fatalf("plan %+v", r)
	}
	if writes(f.prog) != 0 {
		t.Fatal("planning wrote")
	}
	if d := f.approve(r); !d.Done || !strings.Contains(d.Text, "只用这一次") {
		t.Fatalf("approve %+v", d)
	}
	r = f.run(r.ID)
	if r.State != "live" || r.Label != "已上线" || !r.Tiers[0] || !r.Tiers[1] || !r.Tiers[2] || len(r.Checks) != 4 || r.Window == "" || r.Held {
		t.Fatalf("live %+v", r)
	}
	if calls(f.prog, "merge") != 1 || calls(f.prog, "deploy") != 1 || calls(f.prog, "verify") != 1 || calls(f.prog, "rollback") != 0 {
		t.Fatalf("calls %d %d %d", calls(f.prog, "merge"), calls(f.prog, "deploy"), calls(f.prog, "verify"))
	}
	log, _ := os.ReadFile(f.prog + ".log")
	for _, want := range []string{`"request":"` + r.Code + `-M"`, `"request":"` + r.Code + `-D"`, `"env":"生产环境"`, `"expect":{"live":"v1.7.2","main_head":"a7c41e2`} {
		if !strings.Contains(string(log), want) {
			t.Fatalf("requests miss %s:\n%s", want, log)
		}
	}
	// Each step kept with its code, state, receipt and times (after a
	// restart too: read again from the database).
	r = f.rel(r.ID)
	var steps int
	for _, s := range r.Steps {
		if s.Action != "plan" {
			steps++
			if s.Request == "" || s.State != "done" || s.Receipt == nil || s.Started == 0 || s.Ended == 0 {
				t.Fatalf("step %+v", s)
			}
		}
	}
	if steps != 3 {
		t.Fatalf("steps %d", steps)
	}
	// The same approval again, and the same button again: nothing written.
	before := writes(f.prog)
	d, _ := ApproveRelease(f.ctx, f.db, f.env, f.team.ID, Approve{Release: r.ID, Digest: r.Digest, Request: f.request(), Owner: true})
	f.run(r.ID)
	if d.Done || !strings.Contains(d.Text, "只用一次") || writes(f.prog) != before {
		t.Fatalf("second approval %+v writes %d", d, writes(f.prog)-before)
	}
	if f.model() != runsBefore {
		t.Fatal("a model was called")
	}
}

// 配置：绝对路径、存在、普通文件、不是链接、可执行，任一项不满足拒绝保存；之后
// 程序被替换、改成链接、去掉执行位，都不调用（调用次数为零），并写明原因。
func TestReleaseConfig(t *testing.T) {
	f := newRelFx(t)
	dir := filepath.Dir(f.prog)
	os.WriteFile(filepath.Join(dir, "plain"), []byte("#!/bin/sh\n"), 0o644)
	os.Symlink(f.prog, filepath.Join(dir, "link"))
	os.Mkdir(filepath.Join(dir, "folder"), 0o755)
	for path, want := range map[string]string{
		"relative/fake-release":       "绝对路径",
		filepath.Join(dir, "missing"): "不存在",
		filepath.Join(dir, "plain"):   "没有执行权限",
		filepath.Join(dir, "link"):    "链接",
		filepath.Join(dir, "folder"):  "不是普通文件",
	} {
		if _, err := SetReleaseConfig(f.ctx, f.db, f.env, f.team.ID, path, []ReleaseEnv{{"生产环境", true}}); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", path, err)
		}
	}
	c, _ := ReleaseConfigOf(f.ctx, f.db, f.team.ID)
	if c.Program != f.prog || len(c.SHA) != 64 {
		t.Fatalf("config changed by a refused save %+v", c)
	}
	for name, tamper := range map[string]func(prog string){
		"replaced": func(prog string) { os.Remove(prog); os.WriteFile(prog, []byte("#!/bin/sh\necho replaced\n"), 0o755) },
		"link":     func(prog string) { os.Remove(prog); os.Symlink("/bin/echo", prog) },
		"no exec":  func(prog string) { os.Chmod(prog, 0o644) },
	} {
		g := newRelFx(t)
		tamper(g.prog)
		p, err := PlanRelease(g.ctx, g.db, g.env, g.team.ID, PlanIn{Task: g.id, Commit: releaseCommit, Env: "生产环境", Request: g.request()})
		if err != nil || p.Release != nil || !strings.Contains(p.Text, "发布执行程序") {
			t.Fatalf("%s: planned %+v %v", name, p, err)
		}
		if calls(g.prog, "") != 0 {
			t.Fatalf("%s: a tampered program was called", name)
		}
	}
	// Without a program: 准备发布 says what is missing.
	h := newNeedFx(t, false)
	id, _ := h.tested("需求")
	h.deliver(id, loopReport("通过", rows("实测通过", "实测通过", "实测通过", "实测通过"), nil, nil, nil))
	w := h.get(id)
	if p := ReleaseReady(h.ctx, h.db, w, w.Assessment); !strings.Contains(p, "还没有配置发布执行程序") {
		t.Fatalf("ready %q", p)
	}
	p, _ := PlanRelease(h.ctx, h.db, h.env, h.team.ID, PlanIn{Task: id, Commit: releaseCommit, Env: "生产环境", Request: h.request()})
	if p.Release != nil || !strings.Contains(p.Text, "还没有配置") {
		t.Fatalf("planned without a program %+v", p)
	}
}

// 计划失效的六种情况：过期、计划摘要变化、主分支更新、线上版本变化、构建包变
// 化、程序摘要变化。每种都：计划失效并列出差异，电脑和手机的旧按钮都不再生效，
// 写动作为零。
func TestReleaseVoid(t *testing.T) {
	cases := []struct {
		name   string
		change func(f *relFx, r *Release)
		want   string
	}{
		{"expired", func(f *relFx, r *Release) {
			f.db.Exec("UPDATE team_release SET expires_at=? WHERE id=?", f.env.now()-1, r.ID)
		}, "已过期"},
		{"digest", func(f *relFx, r *Release) {
			f.db.Exec("UPDATE team_release SET plan=replace(plan,'全部用户','部分用户') WHERE id=?", r.ID)
		}, "摘要对不上"},
		{"main", func(f *relFx, r *Release) {
			p := platform(t, f.prog)
			p.MainHead = "76d9c010000000000000000000000000000000bb"
			setPlatform(t, f.prog, p)
		}, "主分支从 a7c41e2 变成 76d9c01"},
		{"live", func(f *relFx, r *Release) {
			p := platform(t, f.prog)
			p.Live = &Build{ID: "v1.7.3", Version: "v1.7.3"}
			setPlatform(t, f.prog, p)
		}, "线上版本从 v1.7.2"},
		{"build", func(f *relFx, r *Release) {
			p := platform(t, f.prog)
			p.Build = &Build{ID: "B-181", Version: "v1.8.0", Digest: "sha256:181", Commit: releaseCommit}
			setPlatform(t, f.prog, p)
		}, "构建包从"},
		{"program", func(f *relFx, r *Release) {
			// The program is configured again, as another file (a new SHA).
			b, _ := os.ReadFile(f.prog)
			os.Remove(f.prog)
			os.WriteFile(f.prog, append(b, 0), 0o755)
			SetReleaseConfig(f.ctx, f.db, f.env, f.team.ID, f.prog, []ReleaseEnv{{"生产环境", true}})
		}, "发布执行程序换了一个"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := newRelFx(t)
			r := f.plan()
			c.change(f, r)
			d := f.approve(r)
			r2 := f.rel(r.ID)
			if d.Done || r2.State != "void" || r2.Label != "计划已失效" || !strings.Contains(strings.Join(r2.Diff, "；"), c.want) || r2.Held {
				t.Fatalf("not void: %+v %+v", d, r2)
			}
			// The phone's old confirm button for this plan: nothing.
			env := f.env
			env.Phone = (&fakePhone{}).rcpt(0)
			_, text, _, err := PhoneAction(f.ctx, f.db, env, f.id, ReleaseOption("ok", r.ID, r.Digest), "lark:evt-old")
			if err != nil || !strings.Contains(text, "已失效") {
				t.Fatalf("phone old button %q %v", text, err)
			}
			f.run(r.ID)
			if writes(f.prog) != 0 {
				t.Fatalf("writes %d", writes(f.prog))
			}
		})
	}
}

// 越权：非项目主人点批准不生效；设计批准、体验通过、测试通过都不产生发布授权。
func TestReleaseNotOwner(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	d, err := ApproveRelease(f.ctx, f.db, f.env, f.team.ID, Approve{Release: r.ID, Digest: r.Digest, Request: f.request(), Owner: false, Channel: "lark"})
	if err != nil || d.Done || !strings.Contains(d.Text, "只有项目主人") {
		t.Fatalf("not owner %+v %v", d, err)
	}
	// The phone without a verified owner chat (env.Phone nil): not an approval.
	_, text, _, _ := PhoneAction(f.ctx, f.db, f.env, f.id, ReleaseOption("ok", r.ID, r.Digest), "lark:evt-x")
	if !strings.Contains(text, "回到电脑") || !strings.Contains(text, "没有生效") {
		t.Fatalf("unverified phone %q", text)
	}
	// Everything before (design approval, passed experience, passed test)
	// happened in the fixture: no release is approved by them.
	if r := f.rel(r.ID); r.State != "plan" || r.ApprovedAt != 0 {
		t.Fatalf("approved without the owner %+v", r)
	}
	f.run(r.ID)
	if writes(f.prog) != 0 {
		t.Fatal("wrote without an approval")
	}
	// 暂不发布: void, nothing written; the old button does nothing.
	if d, _ := CancelRelease(f.ctx, f.db, f.env, f.team.ID, r.ID, f.request()); !d.Done {
		t.Fatalf("cancel %+v", d)
	}
	if d := f.approve(r); d.Done || writes(f.prog) != 0 {
		t.Fatalf("approved a cancelled plan %+v", d)
	}
}

// 只有「建议上线」的最新评估能准备发布；提交改动和评估版本不一致时不出计划并列
// 出差异文件；环境只能选配置里的。
func TestReleasePlanChecks(t *testing.T) {
	f := newRelFx(t)
	p, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: strings.Repeat("d", 40), Env: "生产环境", Request: f.request()})
	if err != nil || p.Release != nil || len(p.Diff) != 1 || p.Diff[0] != "修改 src/invite.go" || !strings.Contains(p.Text, "不一致") {
		t.Fatalf("mismatch %+v %v", p, err)
	}
	if _, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: releaseCommit, Env: "火星环境", Request: f.request()}); err == nil {
		t.Fatal("unknown environment")
	}
	if calls(f.prog, "") != 0 {
		t.Fatal("the program was asked for a mismatched commit")
	}
	g := newNeedFx(t, false)
	id, _ := g.tested("需求")
	g.env.Isolation = func(context.Context, Member) string { return "未验证" }
	g.deliver(id, loopReport("退回", rows("实测通过", "实测通过", "失败", "实测通过"), []string{smallScreen}, nil, nil))
	w := g.get(id)
	if p := ReleaseReady(g.ctx, g.db, w, w.Assessment); !strings.Contains(p, "建议上线") {
		t.Fatalf("hold could plan: %q", p)
	}
}

// 执行途中主分支变化：合并后主分支被别人更新，部署前核对发现，后续停下；页面写明
// 已合并、未部署；部署调用为零。
func TestReleaseMainMovesMidway(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	f.approve(r)
	if more, err := RunRelease(f.ctx, f.db, f.env, r.ID); err != nil || !more {
		t.Fatalf("merge %v %v", more, err)
	}
	p := platform(t, f.prog)
	p.MainHead = "99999990000000000000000000000000000000ee"
	setPlatform(t, f.prog, p)
	r = f.run(r.ID)
	if r.State != "paused" || !strings.Contains(r.Reason, "主分支") || strings.Join(r.Done, "、") != "已合并、未部署、未验证" || calls(f.prog, "deploy") != 0 {
		t.Fatalf("midway %+v deploy %d", r, calls(f.prog, "deploy"))
	}
}

// 每步核对上一步回执：合并回执的主分支不是已验收提交时停下，不进入部署。
func TestReleaseReceiptMismatch(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Modes = map[string]string{"merge": "fail"}
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	if r.State != "failed" || calls(f.prog, "deploy") != 0 || !strings.Contains(strings.Join(r.Done, "、"), "合并失败") {
		t.Fatalf("merge failed %+v", r)
	}
	// 已合并但部署失败: kept as it is.
	g := newRelFx(t)
	p = platform(t, g.prog)
	p.Modes = map[string]string{"deploy": "fail"}
	setPlatform(t, g.prog, p)
	r = g.plan()
	g.approve(r)
	r = g.run(r.ID)
	if r.State != "failed" || strings.Join(r.Done, "、") != "已合并、部署失败、未验证" || calls(g.prog, "verify") != 0 {
		t.Fatalf("deploy failed %+v", r)
	}
}

// 同一项目同一环境同时只有一次发布；并发批准只生效一次；并发推进每个写动作只调用
// 一次。
func TestReleaseOneAtATime(t *testing.T) {
	f := newRelFx(t)
	a := f.plan()
	b := f.plan()
	var wg sync.WaitGroup
	res := make([]Decided, 4)
	for i := range res {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			d, err := ApproveRelease(f.ctx, f.db, f.env, f.team.ID, Approve{Release: a.ID, Digest: a.Digest, Request: fmt.Sprintf("appr-req-%d", i), Owner: true, Channel: []string{"console", "lark"}[i%2]})
			if err != nil {
				t.Error(err)
			}
			res[i] = d
		}(i)
	}
	wg.Wait()
	done := 0
	for _, d := range res {
		if d.Done {
			done++
		}
	}
	if done != 1 {
		t.Fatalf("approvals %d: %+v", done, res)
	}
	d := f.approve(b)
	if d.Done || !strings.Contains(d.Text, a.Code+" 正在占用") {
		t.Fatalf("second plan %+v", d)
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 5; j++ {
				if more, _ := RunRelease(f.ctx, f.db, f.env, a.ID); !more {
					return
				}
			}
		}()
	}
	wg.Wait()
	f.run(a.ID)
	if calls(f.prog, "merge") != 1 || calls(f.prog, "deploy") != 1 || calls(f.prog, "verify") != 1 || f.rel(a.ID).State != "live" {
		t.Fatalf("concurrent run calls %d %d %d", calls(f.prog, "merge"), calls(f.prog, "deploy"), calls(f.prog, "verify"))
	}
	// After the first ended, the second may go (its facts changed: main
	// moved, so it is void instead; nothing written by it).
	before := writes(f.prog)
	f.approve(b)
	f.run(b.ID)
	if writes(f.prog) != before || f.rel(b.ID).State != "void" {
		t.Fatalf("second plan after the first: %+v", f.rel(b.ID))
	}
}

// 部署回执丢失（超时）：结束进程，记为结果不明；只用原请求编号查 status，确认已
// 执行后从验证续接；部署只调用一次。
func TestReleaseReceiptLost(t *testing.T) {
	f := newRelFx(t)
	f.env.ReleaseTimeout = 800 * time.Millisecond
	p := platform(t, f.prog)
	p.Modes = map[string]string{"deploy": "lost"}
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	start := time.Now()
	r = f.run(r.ID)
	if r.State != "unclear" || r.Label != "待核对" || time.Since(start) > 10*time.Second || !strings.Contains(r.Reason, "结果不明") {
		t.Fatalf("lost %+v in %s", r, time.Since(start))
	}
	// A restart, then the runner again: nothing resent.
	RecoverReleases(f.ctx, f.db, f.env)
	f.run(r.ID)
	if calls(f.prog, "deploy") != 1 {
		t.Fatalf("deploy resent %d", calls(f.prog, "deploy"))
	}
	p = platform(t, f.prog)
	p.Modes = nil
	setPlatform(t, f.prog, p)
	d := f.act(r.ID, "status")
	log, _ := os.ReadFile(f.prog + ".log")
	if !d.Done || !strings.Contains(string(log), `"of":"`+r.Code+`-D"`) {
		t.Fatalf("status %+v\n%s", d, log)
	}
	r = f.run(r.ID)
	if r.State != "live" || calls(f.prog, "deploy") != 1 || calls(f.prog, "verify") != 1 {
		t.Fatalf("after status %+v deploy %d", r, calls(f.prog, "deploy"))
	}
}

// 重启恢复：写动作记为「发送中」时进程退出，重启后转待核对；status 说没执行，主
// 人重新确认后才用新编号执行一次；status 查不清时只给人工接管，人工接管后不再发
// 出任何动作，主人的记录标为人工来源。
func TestReleaseRestart(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	f.approve(r)
	RunRelease(f.ctx, f.db, f.env, r.ID) // merge
	// AgentRelay stopped right after recording the deploy, before calling.
	f.db.Exec("INSERT INTO team_release_step(release_id,action,attempt,request,state,started_at) VALUES(?,'deploy',1,?,'sending',1)", r.ID, r.Code+"-D")
	if n, _ := RecoverReleases(f.ctx, f.db, f.env); n != 1 {
		t.Fatalf("recovered %d", n)
	}
	if r = f.run(r.ID); r.State != "unclear" || calls(f.prog, "deploy") != 0 {
		t.Fatalf("after restart %+v", r)
	}
	p := platform(t, f.prog)
	p.Status = "not_run"
	setPlatform(t, f.prog, p)
	if d := f.act(r.ID, "status"); !d.Done || f.rel(r.ID).State != "reconfirm" {
		t.Fatalf("not run %+v", d)
	}
	f.run(r.ID)
	if calls(f.prog, "deploy") != 0 {
		t.Fatal("ran without the owner's reconfirmation")
	}
	if d := f.act(r.ID, "reconfirm"); !d.Done {
		t.Fatalf("reconfirm %+v", d)
	}
	r = f.run(r.ID)
	if r.State != "live" || calls(f.prog, "deploy") != 1 || !strings.Contains(stepCodes(r), r.Code+"-D2") {
		t.Fatalf("reconfirmed %+v", r)
	}
	// Status cannot tell: only 人工接管.
	g := newRelFx(t)
	r = g.plan()
	g.approve(r)
	RunRelease(g.ctx, g.db, g.env, r.ID)
	g.db.Exec("INSERT INTO team_release_step(release_id,action,attempt,request,state,started_at) VALUES(?,'deploy',1,?,'sending',1)", r.ID, r.Code+"-D")
	RecoverReleases(g.ctx, g.db, g.env)
	if d := g.act(r.ID, "status"); d.Done || !strings.Contains(d.Text, "人工接管") || g.rel(r.ID).State != "unclear" {
		t.Fatalf("unknown %+v", d)
	}
	d, _ := ActRelease(g.ctx, g.db, g.env, g.team.ID, ReleaseAct{Release: r.ID, Kind: "manual", Note: "已在平台确认部署成功", Request: g.request(), Owner: true})
	r = g.run(r.ID)
	if !d.Done || r.State != "manual" || r.Manual != "已在平台确认部署成功" || calls(g.prog, "deploy") != 0 || calls(g.prog, "verify") != 0 {
		t.Fatalf("manual %+v %+v", d, r)
	}
}

func stepCodes(r *Release) string {
	var s []string
	for _, x := range r.Steps {
		s = append(s, x.Request)
	}
	return strings.Join(s, " ")
}

// 验证失败：暂停后续，保留「已合并、已部署、验证未通过」；回滚是独立计划，原发布
// 授权触发回滚不生效；单独确认后回滚、恢复检查通过；不恢复数据库、不撤销合并。
func TestReleaseVerifyFailsThenRollback(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Checks = append(p.Checks[:3], VerifyCheck{"记账服务", "近 2 分钟错误率 3.8%，超过 1% 上限", false})
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	if r.State != "verify_failed" || r.Label != "验证失败" || strings.Join(r.Done, "、") != "已合并、已部署、验证未通过" || !r.Tiers[0] || r.Tiers[2] || !strings.Contains(r.Reason, "3.8%") {
		t.Fatalf("verify failed %+v", r)
	}
	if d := f.act(r.ID, "rollback"); !d.Done {
		t.Fatalf("rollback plan %+v", d)
	}
	rs, _ := ReleasesOf(f.ctx, f.db, f.id)
	rb := rs[0].Rollback
	if rb == nil || rb.Code != r.Code+"-B" || rb.State != "plan" || rb.Plan.Previous.ID != "v1.7.2" || !rb.Plan.Compatible || rb.Digest == r.Digest {
		t.Fatalf("rollback %+v", rb)
	}
	// The release's approval used on the rollback: nothing.
	d, _ := ApproveRelease(f.ctx, f.db, f.env, f.team.ID, Approve{Release: rb.ID, Digest: r.Digest, Request: f.request(), Owner: true})
	if d.Done || calls(f.prog, "rollback") != 0 {
		t.Fatalf("release approval reused %+v", d)
	}
	if d := f.approve(rb); !d.Done {
		t.Fatalf("rollback approval %+v", d)
	}
	p = platform(t, f.prog)
	p.Checks = []VerifyCheck{{"线上版本", "全部实例已切换至 v1.7.2", true}, {"记账服务", "5 分钟内错误率 0.2%", true}}
	setPlatform(t, f.prog, p)
	rb = f.run(rb.ID)
	if rb.State != "rolled_back" || calls(f.prog, "rollback") != 1 || calls(f.prog, "merge") != 1 || platform(t, f.prog).MainHead != releaseCommit ||
		!strings.Contains(rb.Reason, "不恢复") && !strings.Contains(rb.Reason, "没有恢复") {
		t.Fatalf("rolled back %+v", rb)
	}
	if parent := f.rel(r.ID); parent.State != "rolled_back" || parent.Held {
		t.Fatalf("release after rollback %+v", parent)
	}
}

// 回滚不兼容：证明不了数据兼容时转人工接管，回滚执行次数为零，确认按钮不生效。
func TestReleaseRollbackIncompatible(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Checks[3].Pass = false
	no := false
	p.Compatible = &no
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	f.act(r.ID, "rollback")
	rs, _ := ReleasesOf(f.ctx, f.db, f.id)
	rb := rs[0].Rollback
	if rb.State != "blocked" || !strings.Contains(rb.Reason, "证明不了数据兼容") || rb.Label != "转人工接管" {
		t.Fatalf("blocked %+v", rb)
	}
	if d := f.approve(rb); d.Done {
		t.Fatalf("approved a blocked rollback %+v", d)
	}
	f.run(rb.ID)
	if calls(f.prog, "rollback") != 0 {
		t.Fatal("rolled back without compatibility")
	}
}

// 二次故障：回滚后的恢复检查也失败，转人工接管，不再发出任何动作。
func TestReleaseSecondFailure(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Checks[3].Pass = false
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	f.run(r.ID)
	f.act(r.ID, "rollback")
	rs, _ := ReleasesOf(f.ctx, f.db, f.id)
	rb := rs[0].Rollback
	f.approve(rb)
	rb = f.run(rb.ID)
	if rb.State != "manual" || calls(f.prog, "rollback") != 1 || calls(f.prog, "verify") != 2 {
		t.Fatalf("second failure %+v", rb)
	}
	before := calls(f.prog, "")
	f.run(rb.ID)
	if calls(f.prog, "") != before {
		t.Fatal("called after 人工接管")
	}
}

// 暂停后续操作只阻止下一步，并写明哪些变化已经生效。
func TestReleasePause(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	f.approve(r)
	RunRelease(f.ctx, f.db, f.env, r.ID) // merge
	if d := f.act(r.ID, "pause"); !d.Done || !strings.Contains(d.Text, "已合并") {
		t.Fatalf("pause %+v", d)
	}
	r = f.run(r.ID)
	if r.State != "paused" || calls(f.prog, "deploy") != 0 || !strings.Contains(r.Reason, "已合并、未部署") {
		t.Fatalf("paused %+v", r)
	}
}

// 协议：动作名只接受六种；回复超长按失败；回复里的 shell 元字符、路径穿越只当数据；
// stderr 脱敏（没有本机路径和令牌）；超时结束进程。
func TestReleaseProtocol(t *testing.T) {
	f := newRelFx(t)
	c, _ := ReleaseConfigOf(f.ctx, f.db, f.team.ID)
	before := calls(f.prog, "")
	if _, _, err := callProgram(f.ctx, f.env, c, releaseReq{Request: "R-1-X", Action: "push"}); err == nil || calls(f.prog, "") != before {
		t.Fatalf("unknown action called: %v", err)
	}
	p := platform(t, f.prog)
	p.Secret = "ghp_abcdefghijklmnopqrstuvwxyz0123456789AB"
	p.Modes = map[string]string{"merge": "big"}
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	// A write action's reply over the limit: it may have done part of
	// its work, so it is unclear (not failed) and never sent again.
	if r.State != "unclear" || !strings.Contains(r.Reason, "超过") || !strings.Contains(r.Reason, "可能已经执行了一部分") ||
		strings.Join(r.Done, "、") != "合并结果不明、未部署、未验证" || calls(f.prog, "merge") != 1 {
		t.Fatalf("big %+v", r)
	}
	for _, s := range r.Steps {
		if strings.Contains(s.Log, "ghp_") || strings.Contains(s.Log, f.prog) || strings.Contains(s.Log, "/private/") {
			t.Fatalf("log not redacted: %q", s.Log)
		}
	}
	g := newRelFx(t)
	p = platform(t, g.prog)
	p.Modes = map[string]string{"merge": "bad"}
	setPlatform(t, g.prog, p)
	r = g.plan()
	g.approve(r)
	r = g.run(r.ID)
	if r.State != "unclear" || !strings.Contains(r.Reason, "不是约定的 JSON") || calls(g.prog, "deploy") != 0 || calls(g.prog, "merge") != 1 {
		t.Fatalf("bad answer %+v", r)
	}
	// The read-only actions keep failing: a plan reply that is too long
	// makes no plan.
	k := newRelFx(t)
	p = platform(t, k.prog)
	p.Modes = map[string]string{"plan": "big"}
	setPlatform(t, k.prog, p)
	if pl, err := PlanRelease(k.ctx, k.db, k.env, k.team.ID, PlanIn{Task: k.id, Commit: releaseCommit, Env: "生产环境", Request: k.request()}); err != nil || pl.Release != nil || !strings.Contains(pl.Text, "按失败处理") {
		t.Fatalf("plan big %+v %v", pl, err)
	}
	if _, err := os.Stat("/etc/passwd"); err != nil {
		t.Skip()
	}
	h := newRelFx(t)
	h.env.ReleaseTimeout = 500 * time.Millisecond
	p = platform(t, h.prog)
	p.Modes = map[string]string{"merge": "hang"}
	setPlatform(t, h.prog, p)
	r = h.plan()
	h.approve(r)
	start := time.Now()
	r = h.run(r.ID)
	if r.State != "unclear" || time.Since(start) > 8*time.Second {
		t.Fatalf("timeout %+v %s", r, time.Since(start))
	}
}

// 零调用：待授权、计划失效、发布暂停、结果不明、人工接管、无任务六种状态，模拟时
// 钟跑 24 小时（每 15 分钟唤醒、恢复、浏览），写动作和模型调用都为零。
func TestReleaseIdleDay(t *testing.T) {
	clock := time.Date(2026, 12, 24, 9, 0, 0, 0, time.Local)
	var fxs []*relFx
	mk := func(to func(f *relFx, r *Release)) {
		f := newRelFx(t)
		f.env.Now = func() time.Time { return clock }
		r := f.plan()
		if to != nil {
			to(f, r)
		}
		fxs = append(fxs, f)
	}
	mk(nil) // 待授权
	mk(func(f *relFx, r *Release) {
		f.db.Exec("UPDATE team_release SET expires_at=0 WHERE id=?", r.ID)
		f.approve(r)
	}) // 计划失效
	mk(func(f *relFx, r *Release) {
		f.approve(r)
		RunRelease(f.ctx, f.db, f.env, r.ID)
		f.act(r.ID, "pause")
		f.run(r.ID)
	})
	mk(func(f *relFx, r *Release) {
		f.approve(r)
		RunRelease(f.ctx, f.db, f.env, r.ID)
		f.db.Exec("INSERT INTO team_release_step(release_id,action,attempt,request,state,started_at) VALUES(?,'deploy',1,'x','sending',1)", r.ID)
		RecoverReleases(f.ctx, f.db, f.env)
	})
	mk(func(f *relFx, r *Release) { f.act(r.ID, "manual") })
	empty := newNeedFx(t, false)
	base := make([]int, len(fxs))
	for i, f := range fxs {
		base[i] = writes(f.prog)
	}
	for i := 0; i < 96; i++ {
		clock = clock.Add(15 * time.Minute)
		for _, f := range fxs {
			ids, _ := ReleasesToRun(f.ctx, f.db)
			for _, id := range ids {
				t.Fatalf("release %d runnable while waiting", id)
			}
			RecoverReleases(f.ctx, f.db, f.env)
			ReleasesOf(f.ctx, f.db, f.id)
		}
		if ids, _ := ReleasesToRun(empty.ctx, empty.db); len(ids) != 0 {
			t.Fatal("runnable with no task")
		}
	}
	for i, f := range fxs {
		if writes(f.prog) != base[i] || f.model() != 0 {
			t.Fatalf("case %d: writes %d models %d", i, writes(f.prog)-base[i], f.model())
		}
	}
	states := []string{}
	for _, f := range fxs {
		rs, _ := ReleasesOf(f.ctx, f.db, f.id)
		states = append(states, rs[0].State)
	}
	if strings.Join(states, ",") != "plan,void,paused,unclear,manual" {
		t.Fatalf("states %v", states)
	}
}

// 部署脚本先改了线上状态再 exit 1：记为结果不明，不记失败；「已经生效的变化」写
// 部署结果不明；只用原请求编号查询，查到已执行就从验证续接；部署只调用一次。
func TestReleaseDeployPartial(t *testing.T) {
	f := newRelFx(t)
	p := platform(t, f.prog)
	p.Modes = map[string]string{"deploy": "partial"}
	setPlatform(t, f.prog, p)
	r := f.plan()
	f.approve(r)
	r = f.run(r.ID)
	if r.State != "unclear" || !strings.Contains(r.Reason, "退出码 1") || !strings.Contains(r.Reason, "可能已经执行了一部分") ||
		strings.Join(r.Done, "、") != "已合并、部署结果不明、未验证" {
		t.Fatalf("partial deploy %s %q %v", r.State, r.Reason, r.Done)
	}
	if live := platform(t, f.prog).Live; live == nil || live.ID != "B-180" {
		t.Fatalf("the fake did not change the platform: %+v", live)
	}
	p = platform(t, f.prog)
	p.Modes = nil
	setPlatform(t, f.prog, p)
	f.act(r.ID, "status")
	r = f.run(r.ID)
	if r.State != "live" || calls(f.prog, "deploy") != 1 || calls(f.prog, "merge") != 1 || calls(f.prog, "verify") != 1 {
		t.Fatalf("after status %s: merge %d deploy %d verify %d", r.State, calls(f.prog, "merge"), calls(f.prog, "deploy"), calls(f.prog, "verify"))
	}
	log, _ := os.ReadFile(f.prog + ".log")
	if !strings.Contains(string(log), `"of":"`+r.Code+`-D"`) {
		t.Fatalf("status not asked with the original request:\n%s", log)
	}
}

// 计划失效后重新生成：主分支离开了评估版本的基线时不出计划，写明差异，给「交给
// 团队重新核验」；只因过期失效的计划可以重新生成。
func TestReleaseReplanAfterVoid(t *testing.T) {
	f := newRelFx(t)
	r := f.plan()
	p := platform(t, f.prog)
	p.MainHead = "d00dfeed0000000000000000000000000000beef"
	setPlatform(t, f.prog, p)
	if d := f.approve(r); d.Done || !strings.Contains(d.Text, "交给团队重新核验") {
		t.Fatalf("approve after main moved %+v", d)
	}
	if v := f.rel(r.ID); v.State != "void" || v.VoidKind != "changed" || v.MovedTo != p.MainHead || v.Label != "计划已失效" {
		t.Fatalf("void %+v", v)
	}
	pl, err := PlanRelease(f.ctx, f.db, f.env, f.team.ID, PlanIn{Task: f.id, Commit: releaseCommit, Env: "生产环境", Request: f.request()})
	if err != nil || pl.Release != nil || pl.Moved == nil || pl.Moved.From != pickCommit || pl.Moved.To != p.MainHead ||
		!strings.Contains(pl.Text, "主分支已从 a7c41e2 变成 d00dfee") || !strings.Contains(pl.Text, "交给团队重新核验") {
		t.Fatalf("replan after main moved %+v %v", pl, err)
	}
	if writes(f.prog) != 0 {
		t.Fatal("wrote")
	}
	w, _ := GetWork(f.ctx, f.db, f.team.ID, f.id, f.env.Handoff)
	if w.Label != "计划已失效" {
		t.Fatalf("label %q", w.Label)
	}

	// Expired only: planned again, and the new plan goes live.
	g := newRelFx(t)
	r = g.plan()
	clock := g.env.now()
	g.env.Now = func() time.Time { return time.UnixMilli(clock).Add(PlanValid + time.Minute) }
	if d := g.approve(r); d.Done || !strings.Contains(d.Text, "可以重新生成计划") {
		t.Fatalf("expired %+v", d)
	}
	if v := g.rel(r.ID); v.VoidKind != "expired" || v.MovedTo != "" {
		t.Fatalf("expired void %+v", v)
	}
	r2 := g.plan()
	if r2.ID == r.ID || r2.Plan.Base != pickCommit {
		t.Fatalf("replan %+v", r2)
	}
	g.approve(r2)
	if r2 = g.run(r2.ID); r2.State != "live" {
		t.Fatalf("replanned %s %s", r2.State, r2.Reason)
	}
}
