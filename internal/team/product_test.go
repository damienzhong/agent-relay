package team

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// devText is the developer's report of product version n: the
// summary, the self-test (one run, one simulated, one not verified), two
// screenshots and a recording, and a local try whose demo data is not
// named.
func devText(n int, change string) string {
	return fmt.Sprintf("结论：已完成\n\n## 改动摘要\n- %s\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n"+
		"| 成员页可以发起邀请 | 实测通过 | 在模拟器上点了邀请按钮 |\n| 受邀人默认只能查看账本 | 模拟通过 | 只跑了替身 |\n| 邀请链接过期 | 未验证 | 缺真实时钟 |\n\n"+
		"## 截图与录屏\n| 编号 | 画面 | 文件 | 来源 |\n|---|---|---|---|\n| 01 | 成员页 | 01-members.png | 真实运行 |\n| 02 | 邀请权限 | 02-invite.png | 模拟 |\n| 03 | 邀请流程录屏 | 03-flow.avi | 真实运行 |\n\n"+
		"## 本机试用\n- 版本：成品第 %d 版\n- 设备：合成模拟器 A\n- 身份：测试账号 demo01\n- 环境：本地测试后端\n- 演示数据：\n- 打开方式：http://127.0.0.1:18765/members\n\n## 怎么体验\n- 打开成员页\n", change, n)
}

// delivered approves designV1 and has the developer deliver product
// version 1 (a change in the copy, the media in the step's folder).
func (n *needFx) delivered(goal string) (int64, *Work) {
	n.t.Helper()
	id, w := n.approved(goal)
	if err := os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600); err != nil {
		n.t.Fatal(err)
	}
	n.deliver(id, devText(1, "新增邀请入口"), "01-members.png", "02-invite.png", "03-flow.avi")
	return id, n.state(id, "pending")
}

func (n *needFx) decideProduct(id int64, d Decide) Decided {
	n.t.Helper()
	d.Task = id
	if d.Request == "" {
		d.Request = n.request()
	}
	r, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, d)
	if err != nil {
		n.t.Fatal(err)
	}
	return r
}

func (n *needFx) mark(id int64, in MarkIn) (int64, error) {
	in.Task = id
	if in.Request == "" {
		in.Request = n.request()
	}
	return SaveMark(n.ctx, n.db, n.env, n.team.ID, in)
}

func (n *needFx) steps(id int64, kind string) int {
	var c int
	n.db.QueryRow("SELECT COUNT(*) FROM team_step WHERE task_id=? AND kind=?", id, kind).Scan(&c)
	return c
}

// 01A–C：成品页给出成品第几版、批准设计第几版、交付人、改动摘要、已测和未实
// 测分开的自测；截图、录屏、本机试用各自标明来源；录屏放不了时说明原因、退回
// 截图；本机试用缺一项就不能打开并写明缺什么。
func TestProductPage(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	if w.Label != "等你体验" || len(w.Products) != 1 {
		t.Fatalf("delivered %q %+v", w.Label, w.Products)
	}
	p := w.Products[0]
	if p.N != 1 || p.Design != 1 || p.Member != n.dev.Name || p.Verdict != "已完成" || p.Digest == "" || p.Changed || p.Digest != w.Delivery.Digest {
		t.Fatalf("product %+v delivery %+v", p, w.Delivery)
	}
	if len(p.Summary) != 1 || p.Summary[0] != "新增邀请入口" || len(p.Tested) != 1 || len(p.Untested) != 2 || p.Untested[0].Result != Simulated || p.Untested[1].Result != Unverified {
		t.Fatalf("self-test %+v %+v %+v", p.Summary, p.Tested, p.Untested)
	}
	if len(p.Media) != 3 || p.Media[0].Source != SourceReal || p.Media[1].Source != SourceMock || p.Media[0].Problem != "" || p.Media[1].SHA == "" {
		t.Fatalf("media %+v", p.Media)
	}
	if v := p.Media[2]; v.Kind != "video" || v.Problem != "format" || !strings.Contains(p.NoVideo, "浏览器放不了") || !strings.Contains(p.NoVideo, "先看截图") {
		t.Fatalf("recording %+v %q", v, p.NoVideo)
	}
	if p.Try == nil || p.Try.Ready || p.Try.Open != "" || len(p.Try.Missing) != 1 || p.Try.Missing[0] != "演示数据" {
		t.Fatalf("try %+v", p.Try)
	}
	// The recording missing altogether says so too.
	os.Remove(filepath.Join(n.env.Handoff, needDir(w), "03-flow.avi"))
	if p := n.get(id).Products[0]; !strings.Contains(p.NoVideo, "录屏") {
		t.Fatalf("no recording %q", p.NoVideo)
	}
}

// 本机试用的五项核对和本机地址：任何一项对不上都不能打开。
func TestCheckTry(t *testing.T) {
	ok := map[string]string{"版本": "成品第 2 版", "设备": "合成模拟器", "身份": "测试账号", "环境": "本地", "演示数据": "合成数据", "打开方式": "http://localhost:3000/"}
	if c := checkTry(2, ok); !c.Ready || c.Open != "http://localhost:3000/" {
		t.Fatalf("ready %+v", c)
	}
	for _, c := range []struct{ key, value, missing string }{
		{"版本", "成品第 1 版", "版本"},
		{"设备", "未知", "设备"},
		{"身份", "用户的账号", "身份"},
		{"环境", "生产测试", "环境"},
		{"演示数据", "线上真实数据", "演示数据"},
		{"打开方式", "https://demo.example.com/", "打开方式"},
		{"打开方式", "http://192.168.1.5:3000/", "打开方式"},
	} {
		kv := map[string]string{}
		for k, v := range ok {
			kv[k] = v
		}
		kv[c.key] = c.value
		got := checkTry(2, kv)
		if got.Ready || got.Open != "" || len(got.Missing) != 1 || got.Missing[0] != c.missing {
			t.Errorf("%s=%s: %+v", c.key, c.value, got)
		}
	}
}

// 02A–C：在第二张截图上框选、加箭头、删掉一条、清除再加，多条反馈；坐标按
// 原图比例存；发送后研发出第 2 版，交接里只有截图、标注和文字；第 1 版和它的
// 反馈都还在；旧版的「通过体验」不再送测；第 2 版接着第 1 版的副本做。
func TestProductFeedbackRound(t *testing.T) {
	n := newNeedFx(t, false)
	id := n.need("加一个邀请家人的入口")
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "revise", Text: "PRODUCT_CHAT_DO_NOT_COPY 请把权限说明放到按钮上方。"})
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w = n.state(id, "pending")
	n.decide(id, Decide{Step: w.Designs[1].Step, Kind: "approve"})
	w = n.state(id, "ready")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n.deliver(id, devText(1, "新增邀请入口"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	v1 := w.Products[0]
	pic := v1.Media[1].File
	// Bad marks are refused.
	for _, bad := range []MarkIn{
		{Step: v1.Step, Path: pic, Shapes: []Shape{{Kind: "box", X1: 0.1, Y1: 0.1, X2: 1.4, Y2: 0.5}}},
		{Step: v1.Step, Path: pic, Shapes: []Shape{{Kind: "circle", X1: 0.1, Y1: 0.1, X2: 0.4, Y2: 0.5}}},
		{Step: v1.Step, Path: filepath.Join(needDir(w), "../../x.png"), Text: "x"},
		{Step: v1.Step, Path: pic},
	} {
		if _, err := n.mark(id, bad); err == nil {
			t.Fatalf("mark accepted %+v", bad)
		}
	}
	m1, err := n.mark(id, MarkIn{Step: v1.Step, Path: pic, Shapes: []Shape{{Kind: "box", X1: 0.62, Y1: 0.40, X2: 0.18, Y2: 0.22}, {Kind: "arrow", X1: 0.9, Y1: 0.9, X2: 0.65, Y2: 0.45}}, Text: "权限说明要放在按钮上方"})
	if err != nil {
		t.Fatal(err)
	}
	m2, _ := n.mark(id, MarkIn{Step: v1.Step, Path: pic, Shapes: []Shape{{Kind: "box", X1: 0.1, Y1: 0.8, X2: 0.3, Y2: 0.9}}, Text: "这里多余"})
	if _, err := n.mark(id, MarkIn{Step: v1.Step, Remove: true, ID: m2}); err != nil {
		t.Fatal(err)
	}
	// The same request twice is one mark.
	req := n.request()
	a, _ := n.mark(id, MarkIn{Step: v1.Step, Path: v1.Media[0].File, Text: "标题改成「家人」", Request: req})
	b, _ := n.mark(id, MarkIn{Step: v1.Step, Path: v1.Media[0].File, Text: "标题改成「家人」", Request: req})
	if a != b {
		t.Fatalf("repeated mark %d %d", a, b)
	}
	marks := n.get(id).Products[0].Marks
	if len(marks) != 2 || marks[0].ID != m1 || marks[0].Sent || marks[0].SHA != v1.Media[1].SHA {
		t.Fatalf("marks %+v", marks)
	}
	if s := marks[0].Shapes[0]; s.X1 != 0.18 || s.Y1 != 0.22 || s.X2 != 0.62 || s.Y2 != 0.40 {
		t.Fatalf("box not normalised %+v", s)
	}
	r := n.decideProduct(id, Decide{Step: v1.Step, Kind: "revise", Text: "整体再紧凑一点"})
	if !r.Done || r.Latest != 2 || !strings.Contains(r.Text, "2 条标注") {
		t.Fatalf("revise %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 || devFrom(w.Step) != 1 || w.Step.MemberID != n.dev.ID {
		t.Fatalf("v2 step %+v", w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	for _, want := range []string{"用户对成品第 1 版的反馈", v1.Media[1].SHA, "(0.1800, 0.2200) → (0.6200, 0.4000)", "箭头：(0.9000, 0.9000) → (0.6500, 0.4500)", "权限说明要放在按钮上方", "整体再紧凑一点", "受邀人默认只能查看账本"} {
		if !strings.Contains(string(src), want) {
			t.Fatalf("v2 source misses %q:\n%s", want, src)
		}
	}
	if strings.Contains(string(src), "PRODUCT_CHAT_DO_NOT_COPY") || strings.Contains(string(src), "这里多余") || strings.Contains(string(src), "用户的需求") {
		t.Fatalf("v2 source carries other talk:\n%s", src)
	}
	// The new copy goes on from version 1.
	if b, err := os.ReadFile(filepath.Join(w.Snapshot, "src", "invite.go")); err != nil || !strings.Contains(string(b), "V1") {
		t.Fatalf("v2 copy %v %s", err, b)
	}
	// Version 1's buttons do nothing now (phone or console).
	if r := n.decideProduct(id, Decide{Step: v1.Step, Kind: "approve", Channel: "lark"}); r.Done || !strings.Contains(r.Text, "第 1 版") || r.Latest != 2 {
		t.Fatalf("old pass %+v", r)
	}
	if _, err := n.mark(id, MarkIn{Step: v1.Step, Path: pic, Text: "迟到的标注"}); err == nil {
		t.Fatal("marked an old version")
	}
	// Version 2.
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V2\n"), 0o600)
	n.deliver(id, devText(2, "权限说明移到按钮上方"), "01-members.png", "02-invite.png", "03-flow.avi")
	w = n.state(id, "pending")
	if len(w.Products) != 2 || w.Products[1].N != 2 || w.Products[1].Digest == v1.Digest {
		t.Fatalf("v2 %+v", w.Products)
	}
	old := w.Products[0]
	if old.Decision == nil || old.Decision.Kind != "revise" || len(old.Marks) != 2 || !old.Marks[0].Sent || len(old.Media) != 3 || old.Summary[0] != "新增邀请入口" {
		t.Fatalf("v1 kept %+v", old)
	}
	if w.Products[1].Summary[0] != "权限说明移到按钮上方" {
		t.Fatalf("v2 summary %+v", w.Products[1].Summary)
	}
	// The phone's old card: nothing moves.
	title, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, DesignOption(PhonePass, 1), "evt-old-card")
	if err != nil || !strings.Contains(text, "第 2 版") || strings.Contains(text, "已交给") || title == "" {
		t.Fatalf("old card %q %v", text, err)
	}
	if c := n.steps(id, StepTest); c != 0 {
		t.Fatalf("test steps %d", c)
	}
}

// 03A：通过体验锁定版本：手机和电脑同时点、同一回执重送都只有一个测试步骤；
// 测试副本是体验过的研发副本（摘要一致），项目主线之后有新提交也不变；测试
// 交接先给验收依据和清单，再给研发自测，没实测的保持「尚未实测」；质量成员
// 在自己的会话里，不是研发用的那个。
func TestProductPassOnce(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	p := w.Products[0]
	// The project's main line moves on after the delivery.
	n.env.Head = func(context.Context) (string, error) { return "ffffffffffffffffffffffffffffffffffffffff", nil }
	var wg sync.WaitGroup
	results := make([]Decided, 4)
	for i := range results {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			ch := []string{"lark", "console", "dingtalk", "console"}[i]
			r, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: p.Step, Kind: "approve", Channel: ch, Request: fmt.Sprintf("pass-req-%d", i)})
			if err != nil {
				t.Error(err)
			}
			results[i] = r
		}(i)
	}
	wg.Wait()
	done, winner := 0, 0
	for i, r := range results {
		if r.Done {
			done, winner = done+1, i
		}
	}
	if done != 1 || n.steps(id, StepTest) != 1 {
		t.Fatalf("passes %d, test steps %d: %+v", done, n.steps(id, StepTest), results)
	}
	if r := n.decideProduct(id, Decide{Step: p.Step, Kind: "approve", Request: fmt.Sprintf("pass-req-%d", winner)}); !r.Done || n.steps(id, StepTest) != 1 {
		t.Fatalf("replay %+v", r)
	}
	// A restart right after: the recheck and the runner's recovery make
	// no second test step.
	if _, _, err := Recover(n.ctx, n.db, time.Now()); err != nil {
		t.Fatal(err)
	}
	prepare(n.ctx, n.db, n.env, id)
	w = n.state(id, "ready")
	if w.Step.Kind != StepTest || w.Step.MemberID != n.qa.ID || w.Label != "等测试开始" || n.steps(id, StepTest) != 1 {
		t.Fatalf("test step %+v %q", w.Step, w.Label)
	}
	if b, err := os.ReadFile(filepath.Join(w.Snapshot, "src", "invite.go")); err != nil || !strings.Contains(string(b), "V1") {
		t.Fatalf("test copy is not the delivered version: %v %s", err, b)
	}
	if _, sum, ok := changesOf(n.env.Handoff, strings.TrimPrefix(w.Snapshot, n.env.Handoff+"/")); !ok || sum != p.Digest {
		t.Fatalf("test copy digest %s, want %s", sum, p.Digest)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	s := string(src)
	basis, self := strings.Index(s, "一、验收依据"), strings.Index(s, "二、研发自测")
	if basis < 0 || self < basis || strings.Index(s, "受邀人默认只能查看账本") > self || !strings.Contains(s, "尚未实测（研发写的是「模拟通过」）：受邀人默认只能查看账本") ||
		!strings.Contains(s, "尚未实测（研发写的是「未验证」）：邀请链接过期") || !strings.Contains(s, p.Digest) {
		t.Fatalf("test source order:\n%s", s)
	}
	if strings.Contains(s, "ffffffff") {
		t.Fatalf("the test source names the new HEAD:\n%s", s)
	}
	j, problem, err := Prepare(n.ctx, n.db, n.env, id, 0)
	if err != nil || problem != "" || j == nil || j.Member.ID != n.qa.ID || j.Snapshot != w.Snapshot || len(j.Writable) != 1 || !strings.Contains(j.Prompt, "独立测试") || !strings.Contains(j.Prompt, w.Snapshot) {
		t.Fatalf("test prepare %+v %q %v", j, problem, err)
	}
	// The developer's copy changed after the pass: not tested.
	devCopy := filepath.Join(n.env.Handoff, "agentrelay", Code(id), "develop-r1", "work", "src", "invite.go")
	os.WriteFile(devCopy, []byte("package export // CHANGED\n"), 0o600)
	if _, problem, _ := Prepare(n.ctx, n.db, n.env, id, 0); !strings.Contains(problem, "改过") {
		t.Fatalf("tested a changed copy: %q", problem)
	}
	os.WriteFile(devCopy, []byte("package export // V1\n"), 0o600)
	// The tester delivers; the record of the pass stays.
	n.deliver(id, "结论：通过\n\n## 检查项与证据\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 实测通过 | 跑了 |\n| 邀请链接过期 | 未验证 | 缺时钟 |\n\n## 发现的问题\n\n| 编号 | 问题 | 类型 | 影响的检查项 | 复现步骤 |\n|---|---|---|---|---|\n| 无 | 无 | | | |\n")
	w = n.state(id, "pending")
	// P2.3.4: one check not run, no problem table rows: 需要决定 (missing evidence).
	if w.Label != "需要决定" || w.Assessment == nil || w.Assessment.Verdict != "decide" || w.Evidence == nil || w.Evidence.Passed != 1 || len(w.Evidence.Gaps) != 1 || !strings.Contains(w.Reason, "不是上线授权") {
		t.Fatalf("tested %q %+v %q", w.Label, w.Evidence, w.Reason)
	}
	if d := w.Products[0].Decision; d == nil || d.Kind != "approve" || d.At == 0 || d.Channel == "" {
		t.Fatalf("pass record %+v", d)
	}
}

// 质量成员绑定的会话就是研发用的那个：不送测。
func TestProductPassNeedsOwnSession(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	// The developer's dispatch of this need ran in a Kiro session; the
	// tester is then bound to that same session.
	var attempt int64
	n.db.QueryRow("SELECT a.id FROM team_attempt a JOIN team_step s ON s.id=a.step_id WHERE s.task_id=? AND s.kind='develop'", id).Scan(&attempt)
	if _, err := n.db.Exec(`INSERT INTO team_run(task_id,attempt_id,member_id,tool,session_id,session_key,write_dir,auto,state,created_at) VALUES(?,?,?,'kiro','dev-session','kiro:dev-session','/x',0,'ended',0)`, id, attempt, n.dev.ID); err != nil {
		t.Fatal(err)
	}
	qa := n.qa
	qa.Session = "dev-session"
	n.reload()
	if _, err := Apply(n.ctx, n.db, Change{Action: "save", TeamID: n.team.ID, ModuleID: n.team.Modules[0].ID, Revision: n.team.Revision, Member: qa}, n.ok); err != nil {
		t.Fatal(err)
	}
	_, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Products[0].Step, Kind: "approve", Request: n.request()})
	var bad Invalid
	if !errors.As(err, &bad) || !strings.Contains(string(bad), "研发在这个需求里用过") || n.steps(id, StepTest) != 0 {
		t.Fatalf("passed into the developer's session: %v", err)
	}
}

// 03B：只允许可见 IDE：通过体验只生成交接指令，停在「待你发送」，没有任何
// 可派发的任务。
func TestProductPassManual(t *testing.T) {
	n := newNeedFx(t, true)
	id, w := n.delivered("加一个邀请家人的入口")
	n.decideProduct(id, Decide{Step: w.Products[0].Step, Kind: "approve"})
	w = n.state(id, "ready")
	if w.Label != "待你发送" || w.Step.Attempt.Mode != "manual" || !strings.Contains(w.Instruction, "独立测试") {
		t.Fatalf("manual %q %+v %q", w.Label, w.Step.Attempt, w.Instruction)
	}
	if ids, _ := Ready(n.ctx, n.db); len(ids) != 0 {
		t.Fatalf("ready %v", ids)
	}
	if j, _, _ := Prepare(n.ctx, n.db, n.env, id, 0); j != nil {
		t.Fatal("a manual test step is prepared for dispatch")
	}
	// Copying is not dispatching.
	if err := n.act(id, "copy"); err != nil {
		t.Fatal(err)
	}
	n.state(id, "ready")
	var runs int
	n.db.QueryRow("SELECT COUNT(*) FROM team_run").Scan(&runs)
	if runs != 0 {
		t.Fatalf("runs %d", runs)
	}
}

// 研发的改动超出已批准设计：不当成新版，回到「等你审核设计」；不能通过体验；
// 交产品后出设计下一版，交接里带研发的说明。
func TestProductPastDesign(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export\n"), 0o600)
	n.deliver(id, "结论：超出设计\n补充：要加一个短信邀请渠道，设计里没有\n\n## 改动摘要\n- 想加短信邀请\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 未验证 | 没做 |\n")
	w = n.state(id, "pending")
	if w.Label != "等你审核设计" || len(w.Products) != 1 || w.Products[0].Digest != "" || w.Products[0].Verdict != "超出设计" {
		t.Fatalf("past design %q %+v", w.Label, w.Products)
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "approve", Request: n.request()}); err == nil {
		t.Fatal("passed a change past the design")
	}
	r := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "redesign", Text: "短信渠道先不做"})
	if !r.Done {
		t.Fatalf("redesign %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDesign || w.Step.Round != 2 || w.Step.MemberID != n.product.ID || n.steps(id, StepTest) != 0 {
		t.Fatalf("design v2 %+v", w.Step)
	}
	src, _ := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	if !strings.Contains(string(src), "成品第 1 版超出了已批准的第 1 版设计") || !strings.Contains(string(src), "要加一个短信邀请渠道") || !strings.Contains(string(src), "短信渠道先不做") {
		t.Fatalf("design v2 source:\n%s", src)
	}
}

// 研发的改动超出已批准设计，你选「让研发按已批准的设计重做」：研发在原设计上出下一版，
// 不经过产品，也不会送测。
func TestProductPastDesignRedo(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export\n"), 0o600)
	n.deliver(id, "结论：超出设计\n补充：要加一个短信邀请渠道，设计里没有\n\n## 改动摘要\n- 想加短信邀请\n\n## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 成员页可以发起邀请 | 未验证 | 没做 |\n")
	w = n.state(id, "pending")
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "revise", Request: n.request()}); err == nil {
		t.Fatal("redo with nothing said")
	}
	r := n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: "按已批准的设计重做，改动不要超出设计。"})
	if !r.Done {
		t.Fatalf("redo %+v", r)
	}
	w = n.state(id, "ready")
	if w.Step.Kind != StepDevelop || w.Step.Round != 2 || w.Step.MemberID != n.dev.ID || n.steps(id, StepTest) != 0 {
		t.Fatalf("develop v2 %+v", w.Step)
	}
}

// 研发副本在交付后改过：不能按它通过体验。
func TestProductCopyChangedAfterDelivery(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Products[0].Copy, "src", "later.go"), []byte("package export\n"), 0o600)
	w = n.get(id)
	if !w.Products[0].Changed {
		t.Fatal("changed copy not seen")
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Products[0].Step, Kind: "approve", Request: n.request()}); err == nil || n.steps(id, StepTest) != 0 {
		t.Fatalf("passed a changed copy: %v", err)
	}
}

// 用替身计数器加模拟时钟跑「等你体验」「标注未发送」「待你发送」「已暂停」各
// 24 小时：没有任何可派发的任务，没有派发记录，没有调用。
func TestProductIdleDay(t *testing.T) {
	n := newNeedFx(t, false)
	clock := time.Date(2026, 12, 20, 9, 0, 0, 0, time.Local)
	n.env.Now = func() time.Time { return clock }
	waiting, _ := n.delivered("需求甲：等你体验")
	marked, mw := n.delivered("需求乙：标注未发送")
	if _, err := n.mark(marked, MarkIn{Step: mw.Products[0].Step, Path: mw.Products[0].Media[1].File, Text: "还没发"}); err != nil {
		t.Fatal(err)
	}
	paused, pw := n.delivered("需求丙：已暂停")
	n.decideProduct(paused, Decide{Step: pw.Products[0].Step, Kind: "approve"})
	if err := n.act(paused, "pause"); err != nil {
		t.Fatal(err)
	}
	n.state(paused, "paused")
	m := newNeedFx(t, true)
	m.env.Now = n.env.Now
	manual, w := m.delivered("需求丁：待你发送")
	m.decideProduct(manual, Decide{Step: w.Products[0].Step, Kind: "approve"})
	m.state(manual, "ready")
	calls := 0
	for h := 0; h < 24*4; h++ {
		clock = clock.Add(15 * time.Minute)
		for _, f := range []*needFx{n, m} {
			ids, err := Ready(f.ctx, f.db)
			if err != nil {
				t.Fatal(err)
			}
			calls += len(ids)
			if _, _, err := Recover(f.ctx, f.db, clock); err != nil {
				t.Fatal(err)
			}
			for _, id := range []int64{waiting, marked, paused, manual} {
				if j, _, _ := Prepare(f.ctx, f.db, f.env, id, 0); j != nil {
					calls++
				}
				_, _ = GetWork(f.ctx, f.db, f.team.ID, id, f.env.Handoff) // browsing
			}
		}
	}
	var runs, credits int
	for _, f := range []*needFx{n, m} {
		var r int
		var c float64
		f.db.QueryRow("SELECT COUNT(*),COALESCE(SUM(credits),0) FROM team_run").Scan(&r, &c)
		runs += r
		credits += int(c)
	}
	if calls != 0 || runs != 0 || credits != 0 {
		t.Fatalf("idle day: dispatchable %d, runs %d, credits %d", calls, runs, credits)
	}
	if w := n.get(marked); len(w.Products[0].Marks) != 1 || w.Products[0].Marks[0].Sent {
		t.Fatalf("draft mark %+v", w.Products[0].Marks)
	}
}

// 04D：单个附件补发：只补发这一版的原件，补发前重新核对；重复点（并发）只发
// 一次；失败后可以再补；超限、被替换、不是交付的附件都不发，给本机查看入口。
func TestProductResend(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.delivered("加一个邀请家人的入口")
	pic := w.Products[0].Media[1].File
	var mu sync.Mutex
	sent := 0
	fail := true
	send := func(name string, data []byte, kind string) error {
		mu.Lock()
		defer mu.Unlock()
		if fail {
			return errors.New("渠道超时")
		}
		sent++
		if name != "02-invite.png" || kind != "image/png" || !strings.HasPrefix(string(data), "PNG 02-invite.png") {
			t.Errorf("sent %s %s %q", name, kind, data)
		}
		return nil
	}
	text, local, err := ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: pic, Request: n.request(), Send: send})
	if err != nil || !strings.Contains(text, "没有成功") || local == "" {
		t.Fatalf("failed send %q %q %v", text, local, err)
	}
	fail = false
	var wg sync.WaitGroup
	for i := 0; i < 3; i++ {
		wg.Add(1)
		req := n.request() // the fixture's counter is not for concurrent use
		go func() {
			defer wg.Done()
			if _, _, err := ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: pic, Request: req, Send: send}); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	text, _, _ = ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: pic, Request: n.request(), Send: send})
	if sent != 1 || !strings.Contains(text, "已经发到手机了") {
		t.Fatalf("sent %d times, last %q", sent, text)
	}
	if text, _, _ := ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: filepath.Join(needDir(w), "report-a1.md"), Request: n.request(), Send: send}); !strings.Contains(text, "不是") {
		t.Fatalf("not an attachment %q", text)
	}
	other := w.Products[0].Media[0].File
	os.WriteFile(filepath.Join(n.env.Handoff, other), []byte("换过的图"), 0o600)
	if text, local, _ := ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: other, Request: n.request(), Send: send}); !strings.Contains(text, "改过") || local == "" || sent != 1 {
		t.Fatalf("replaced %q %q", text, local)
	}
	big := make([]byte, MaxPhoneFile+10)
	copy(big, "PNG ")
	os.WriteFile(filepath.Join(n.env.Handoff, other), big, 0o600)
	n.db.Exec("UPDATE team_screen SET sha256=? WHERE path=?", Digest(big), other)
	if text, local, _ := ResendFile(n.ctx, n.db, n.env, Resend{Task: id, Version: 1, Path: other, Request: n.request(), Send: send}); !strings.Contains(text, "超过") || local == "" || sent != 1 {
		t.Fatalf("too large %q %q", text, local)
	}
	var runs int
	n.db.QueryRow("SELECT COUNT(*) FROM team_run").Scan(&runs)
	if runs != 0 {
		t.Fatalf("resending dispatched %d runs", runs)
	}
}

// 04A/C：手机成品卡写明项目、任务、成品第几版、摘要、未实测项和「仅送测第 n
// 版，不含发布授权」；按钮带版本号；内容里有敏感信息时不发详情。
func TestProductCard(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.delivered("加一个邀请家人的入口")
	c, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil {
		t.Fatal(err)
	}
	if c.Kind != "product" || c.Version != 1 || c.NoPass || !strings.Contains(c.Title, Code(id)) {
		t.Fatalf("card %+v", c)
	}
	for _, want := range []string{"成品第 1 版", "新增邀请入口", "尚未实测", "受邀人默认只能查看账本", "仅送测第 1 版，不含发布授权", "录屏"} {
		if !strings.Contains(c.Body, want) {
			t.Fatalf("card misses %q:\n%s", want, c.Body)
		}
	}
	// 查看成品 names no path of this Mac (accept-r1: the phone chat never gets one).
	_, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, DesignOption(PhonePreview, 1), "evt-preview")
	if err != nil || !strings.Contains(text, "成品第 1 版") || strings.Contains(text, "/") && strings.Contains(text, n.env.Handoff) || strings.Contains(text, "/private/") || strings.Contains(text, "/Users/") {
		t.Fatalf("preview %q %v", text, err)
	}
	_, text, _, err = PhoneAction(n.ctx, n.db, n.env, id, DesignOption(PhoneFeedback, 1), "evt-feedback")
	if err != nil || !strings.Contains(text, "控制台") || !strings.Contains(text, "标注") {
		t.Fatalf("feedback %q %v", text, err)
	}
	_, text, _, err = PhoneAction(n.ctx, n.db, n.env, id, DesignOption(PhonePass, 1), "evt-pass")
	if err != nil || !strings.Contains(text, "通过了成品第 1 版的体验") || n.steps(id, StepTest) != 1 {
		t.Fatalf("pass %q %v", text, err)
	}
	// The same delivery of the tap again: one test step.
	if _, text, _, _ := PhoneAction(n.ctx, n.db, n.env, id, DesignOption(PhonePass, 1), "evt-pass"); n.steps(id, StepTest) != 1 || text == "" {
		t.Fatalf("replayed tap %q", text)
	}
	// A report with a secret: the card leaves the details out.
	m := newNeedFx(t, false)
	id2, w := m.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "x.go"), []byte("package x\n"), 0o600)
	m.deliver(id2, strings.Replace(devText(1, "新增邀请入口"), "新增邀请入口", "用 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB 调了接口", 1), "01-members.png", "02-invite.png")
	c, _ = ProductCard(m.ctx, m.db, m.env, id2)
	if strings.Contains(c.Body, "ghp_") || !strings.Contains(c.Body, "敏感") {
		t.Fatalf("secret on the card:\n%s", c.Body)
	}
}
