package team

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// readText is a developer's report that changed no file: 梳理 done, 汇总
// not, with advice (T-13 那种).
const readText = "结论：已完成\n补充：梳理做完了，没有搬动任何目录，做法等用户选。\n\n## 改动摘要\n- 没有改独立副本里的任何文件。\n\n### 目录是干嘛的\n\n| 目录 | 是什么 |\n|---|---|\n| huiying-font-trial | worktree |\n\n### 整理建议\n1. 用 git worktree move 挪，不是 mv。\n2. logs 先挑出骑牛记的。\n\n" +
	"## 自测检查项\n\n| 检查内容 | 结果 | 验证记录 |\n|---|---|---|\n| 做到用户说的：梳理其他目录是干嘛的 | 实测通过 | ls、git worktree list |\n| 做到用户说的：汇总到 huiying 下 | 未验证 | 没有搬动，等用户选做法 |\n| 原来能用的功能没有被改坏 | 实测通过 | 没有改任何文件 |\n\n## 怎么体验\n- 读上面的表\n"

// 先认清交出来的是什么（v27 17a）：一个人干交上来的版本没改任何文件，按只读的回答展示：
// 「等你选下一步」，不送测、不能合进 main；建议变成管家的一件「要你定」，选了就结束这件活、
// 带着那句话再推荐；手机卡片写做到了什么、没做什么，不发「请体验成品」。
func TestReadOnlyDelivery(t *testing.T) {
	n, id := soloFx(t)
	n.state(id, "ready")
	n.deliver(id, readText)
	w := n.state(id, "pending")
	if w.Delivered != "read" || w.Label != "等你选下一步" || !strings.Contains(w.Reason, "没有改任何文件") || w.Assessment != nil {
		t.Fatalf("read %q %q %q %+v", w.Delivered, w.Label, w.Reason, w.Assessment)
	}
	if w.Ask == 0 || w.Took != nil && w.Took.Credits < 0 {
		t.Fatalf("ask %d took %+v", w.Ask, w.Took)
	}
	p := w.Products[len(w.Products)-1]
	if p.Digest != EmptyChanges || len(p.Advice) != 2 || len(p.Choices) != 0 || strings.Contains(strings.Join(p.Summary, ""), "git worktree move") {
		t.Fatalf("product %+v", p)
	}
	done, not := readDone(&p)
	if len(done) != 1 || done[0] != "梳理其他目录是干嘛的" || len(not) != 1 || not[0] != "汇总到 huiying 下" {
		t.Fatalf("done %v not %v", done, not)
	}
	if _, err := DecideProduct(n.ctx, n.db, n.env, n.team.ID, Decide{Task: id, Step: w.Step.ID, Kind: "approve", Request: n.request()}); err == nil || !strings.Contains(err.Error(), "没有改任何文件") {
		t.Fatalf("passed a version that changed nothing: %v", err)
	}
	card, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil || !card.Read || card.NoPass || card.Solo || !strings.Contains(card.Body, "**做到了**：梳理其他目录是干嘛的") || !strings.Contains(card.Body, "**没做**：汇总到 huiying 下") || strings.Contains(card.Body, "通过") {
		t.Fatalf("card %v %+v", err, card)
	}
	// The ask: 按报告的建议做 · 就这样; it is made once and not posted by itself.
	ask, err := NoteByID(n.ctx, n.db, w.Ask)
	if err != nil || ask.Kind != "ask" || ask.State != "open" || len(ask.Options) != 2 || ask.Options[0] != "按报告的建议做" || ask.Options[1] != "就这样" || ask.Posted == 0 {
		t.Fatalf("ask %+v %v", ask, err)
	}
	if again := n.get(id); again.Ask != ask.ID {
		t.Fatalf("ask made twice %d %d", again.Ask, ask.ID)
	}
	goal := ReadGoal(n.ctx, n.db, n.env, ask, 0)
	if !strings.Contains(goal, Code(id)) || !strings.Contains(goal, "git worktree move") || !strings.Contains(goal, "清单") {
		t.Fatalf("goal %q", goal)
	}
	if ReadGoal(n.ctx, n.db, n.env, ask, 1) != "" {
		t.Fatal("就这样 has a goal")
	}
	_, text, err := ChooseNote(n.ctx, n.db, n.env, ask.ID, 0, n.request(), time.Now())
	if err != nil || !strings.Contains(text, "这一步结束了") {
		t.Fatalf("choose %q %v", text, err)
	}
	n.state(id, "closed")
	if n.steps(id, StepTest) != 0 {
		t.Fatal("a read-only answer went to test")
	}
}

// 小改动交上来没改文件：不自动交给验收，等你选下一步；反馈修改了，原来的「要你定」就关掉。
func TestReadOnlySmallNotTested(t *testing.T) {
	n, id := soloFx(t)
	n.db.Exec("UPDATE team_task SET need_flow='small' WHERE id=?", id)
	n.deliver(id, strings.Replace(readText, "## 整理建议", "## 要你定", 1))
	if err := AutoPass(n.ctx, n.db, n.env, id); err != nil {
		t.Fatal(err)
	}
	w := n.state(id, "pending")
	if w.Label != "等你选下一步" || n.steps(id, StepTest) != 0 || w.Ask == 0 {
		t.Fatalf("small read %q ask %d", w.Label, w.Ask)
	}
	n.decideProduct(id, Decide{Step: w.Step.ID, Kind: "revise", Text: "要真的挪"})
	if _, err := Notes(n.ctx, n.db, n.team.ID, time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if a, _ := NoteByID(n.ctx, n.db, w.Ask); a.State != "closed" {
		t.Fatalf("stale ask open %+v", a)
	}
}

// 要你定：「A：只挪产物；好撤回」读成标题、说明和后果标签；超过三种只取前三种。
func TestReadChoices(t *testing.T) {
	r := parseDev("结论：已完成\n\n## 结论\n- 梳理好了\n\n## 要你定\n- A：只挪产物，worktree 不动；好撤回\n- B：连 worktree 一起挪；要先处理 3 处没提交\n- 先不汇总：什么都不动\n- D：多余的\n\n## 怎么得出的\n- ls、du\n")
	if len(r.choices) != 3 || r.choices[0] != (ReadChoice{Title: "A", Desc: "只挪产物，worktree 不动", Tag: "好撤回"}) || r.choices[1].Tag != "要先处理 3 处没提交" || r.choices[2].Title != "先不汇总" || r.choices[2].Tag != "" {
		t.Fatalf("choices %+v", r.choices)
	}
	if len(r.how) != 1 || len(r.summary) != 1 || r.summary[0] != "梳理好了" {
		t.Fatalf("how %v summary %v", r.how, r.summary)
	}
	if got := readOptions(&Product{Choices: r.choices}); strings.Join(got, "|") != "按 A 做|按 B 做|先不汇总|就这样" {
		t.Fatalf("options %v", got)
	}
}

// 大项目的副本清单超过 512 KB 也能读：没改文件的一版记成「没有改动」，交付时没记下的，
// 打开详情时补记（T-13 那种）。
func TestBigManifestAndBackfill(t *testing.T) {
	n, id := soloFx(t)
	w := n.state(id, "ready")
	manifest := filepath.Join(n.env.Handoff, manifestOf(strings.TrimPrefix(strings.TrimPrefix(w.Snapshot, n.env.Handoff), "/")))
	b, err := os.ReadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	// Pad the manifest's JSON past 512 KB with spaces (still the same files).
	pad := append([]byte(strings.Repeat(" ", 600<<10)), b...)
	if err := os.WriteFile(manifest, pad, 0o600); err != nil {
		t.Fatal(err)
	}
	n.deliver(id, readText)
	w = n.state(id, "pending")
	if w.Delivered != "read" || w.Delivery == nil || len(w.Delivery.Changed) != 0 {
		t.Fatalf("big manifest %q %+v", w.Delivered, w.Delivery)
	}
	n.db.Exec("DELETE FROM team_product WHERE task_id=?", id)
	n.db.Exec("UPDATE team_task SET reason='研发已交付成品第 1 版，等你体验。' WHERE id=?", id)
	if l := n.get(id); l.Label != "等你选下一步" || !strings.Contains(l.Reason, "没有改任何文件") {
		t.Fatalf("backfill %q %q", l.Label, l.Reason)
	}
	var digest string
	n.db.QueryRow("SELECT digest FROM team_product WHERE task_id=?", id).Scan(&digest)
	if digest != EmptyChanges {
		t.Fatalf("digest %q", digest)
	}
}

// 管家直接答（手机 ⑩⑪）：表格变成一行一条；做法是一件「要你定」，点一种就记下推荐、
// 交出那句话；推荐在电脑上处理过了，这件就关掉。
func TestAnswerAsk(t *testing.T) {
	if got := answerLines("先看这张：\n| 目录 | 是什么 | 怎么办 |\n|---|---|---|\n| `huiying/` | 主仓库 | 不动 |\n| logs/ | 日志 | 挑出来 |"); got != "先看这张：\n· huiying/：主仓库，不动\n· logs/：日志，挑出来" {
		t.Fatalf("lines %q", got)
	}
	f := newWorkFx(t)
	now := time.Now()
	reply := `{"flow":"answer","say":"我直接答","answer":"| a | b |\n|---|---|\n| 1 | 2 |","ask":"汇总怎么做？","options":[{"title":"A · 只挪产物","tag":"好撤回","tone":"ok","button":"按 A 做","goal":"把产物挪进 huiying/docs/"},{"title":"先不汇总","button":"就这样"}]}`
	ask := func(req string) Rec {
		r, _, err := AskButler(f.ctx, f.db, f.team.ID, "梳理一下目录", req, Butler{Team: f.team.ID, Tool: "kiro"}, now)
		if err != nil {
			t.Fatal(err)
		}
		r, err = EndRec(f.ctx, f.db, r.ID, Ended{OK: true, Reply: reply}, "", now)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	r := ask("req-aa-1")
	if text := RecText("慧赢", r, *r.Plan); !strings.Contains(text, "· 1：2") || strings.Contains(text, "按 A 做") {
		t.Fatalf("rec text %q", text)
	}
	n, err := AnswerAsk(f.ctx, f.db, r)
	if err != nil || n == nil || len(n.Options) != 2 || n.Options[0] != "按 A 做" || n.Posted == 0 || !strings.Contains(n.Text, "A · 只挪产物（好撤回）") {
		t.Fatalf("ask %+v %v", n, err)
	}
	if g := ReadGoal(f.ctx, f.db, f.env, *n, 0); g != "把产物挪进 huiying/docs/" {
		t.Fatalf("goal %q", g)
	}
	if _, text, err := ChooseNote(f.ctx, f.db, f.env, n.ID, 0, "req-aa-c", now); err != nil || !strings.Contains(text, "按 A 做") {
		t.Fatalf("choose %q %v", text, err)
	}
	if r, _ = RecByID(f.ctx, f.db, r.ID); r.State != "accepted" || r.Chosen != FlowAnswer {
		t.Fatalf("rec %+v", r)
	}
	// Decided on the Mac: the phone's ask closes.
	r2 := ask("req-aa-2")
	n2, _ := AnswerAsk(f.ctx, f.db, r2)
	DecideRec(f.ctx, f.db, r2.ID, "dropped", "", 0, now)
	if err := StaleReadAsks(f.ctx, f.db); err != nil {
		t.Fatal(err)
	}
	if got, _ := NoteByID(f.ctx, f.db, n2.ID); got.State != "closed" {
		t.Fatalf("stale %+v", got)
	}
}
