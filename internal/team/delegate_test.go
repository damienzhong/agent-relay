package team

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const askRec = "结论：需要你决定\n\n## 需要你决定\n### 草稿保留几天？\n- 7 天（推荐）：够用。\n- 30 天：久一点。\n"
const askNoRec = "结论：需要你决定\n\n## 需要你决定\n### 图标用哪种？\n- 线性：轻。\n- 面性：重。\n"

func (n *needFx) told() *[]DelegateCard {
	var cards []DelegateCard
	OnDelegate(func(_ context.Context, c DelegateCard) { cards = append(cards, c) })
	n.t.Cleanup(func() { OnDelegate(nil) })
	return &cards
}

// answerRec: a need whose product member asks, answered by the owner
// (rec: the recommended option).
func (n *needFx) answerRec(i int, rec bool) {
	n.t.Helper()
	id := n.need(fmt.Sprintf("需求 %d", i))
	n.deliver(id, askRec)
	w := n.state(id, "pending")
	a := "7 天"
	if !rec {
		a = "30 天"
	}
	n.decide(id, Decide{Step: w.Designs[0].Step, Kind: "answer", Answers: map[string]string{"草稿保留几天？": a}})
}

// 只从你的选择里学：连着 8 次都选推荐才提议；中间有一次没选推荐就重新数；提议了、你说「还是问我」后不再提这一轮。
func TestDelegationProposal(t *testing.T) {
	n := newNeedFx(t, false)
	cards := n.told()
	for i := 0; i < 4; i++ {
		n.answerRec(i, true)
	}
	n.answerRec(4, false)
	for i := 5; i < 12; i++ {
		n.answerRec(i, true)
	}
	if len(*cards) != 0 {
		t.Fatalf("proposed after 7 in a row: %+v", *cards)
	}
	n.answerRec(12, true)
	if len(*cards) != 1 || (*cards)[0].Proposal == nil || !strings.Contains((*cards)[0].Proposal.Why, "最近 8 次") {
		t.Fatalf("proposal %+v", *cards)
	}
	p := (*cards)[0].Proposal
	if out, _ := DecideDelegation(n.ctx, n.db, p.ID, "decline", "phone", time.Now()); !strings.Contains(out, "还是问你") {
		t.Fatal(out)
	}
	n.answerRec(13, true)
	if len(*cards) != 1 {
		t.Fatalf("proposed again in the same run: %+v", *cards)
	}
	if out, _ := DecideDelegation(n.ctx, n.db, p.ID, "accept", "phone", time.Now()); !strings.Contains(out, "还是问你") {
		t.Fatalf("accept a declined one: %s", out)
	}
}

func (n *needFx) handOver() int64 {
	n.t.Helper()
	r, err := n.db.Exec("INSERT INTO delegation(team_id,kind,state,created_at) VALUES(?,?,'active',0)", n.team.ID, KindRecommended)
	if err != nil {
		n.t.Fatal(err)
	}
	id, _ := r.LastInsertId()
	return id
}

// 交给它定了：每个问题都有推荐就自动回答、发一张卡片、不发设计卡；有一个没推荐照样问你；收回后照样问你。
func TestAutoAnswer(t *testing.T) {
	n := newNeedFx(t, false)
	cards := n.told()
	del := n.handOver()
	id := n.need("草稿")
	n.deliver(id, askRec)
	w := n.state(id, "ready")
	if w.Step.Round != 2 || len(*cards) != 1 || (*cards)[0].Use == nil || (*cards)[0].Use.Answers[0].A != "7 天" {
		t.Fatalf("auto %+v %+v", w.Step, *cards)
	}
	if !Delegated(n.ctx, n.db, w.Designs[0].Step) {
		t.Fatal("not marked delegated")
	}
	var habit int
	n.db.QueryRow("SELECT COUNT(*) FROM answer_habit").Scan(&habit)
	if habit != 0 {
		t.Fatal("an auto answer counted as the owner's")
	}
	id2 := n.need("图标")
	n.deliver(id2, askNoRec)
	n.state(id2, "pending")
	if len(*cards) != 1 {
		t.Fatalf("answered one without a recommendation: %+v", *cards)
	}
	if out, _ := DecideDelegation(n.ctx, n.db, del, "revoke", "console", time.Now()); !strings.Contains(out, "收回了") {
		t.Fatal(out)
	}
	id3 := n.need("草稿 2")
	n.deliver(id3, askRec)
	n.state(id3, "pending")
	if len(*cards) != 1 {
		t.Fatal("answered after 收回")
	}
}

// 改选：下一版还没交，交上来就按新回答重出；已经交了，马上重出；一样的回答、改过一次的不再改。
func TestRechoose(t *testing.T) {
	n := newNeedFx(t, false)
	cards := n.told()
	n.handOver()
	id := n.need("草稿")
	n.deliver(id, askRec)
	u := (*cards)[0].Use
	if out, _ := Rechoose(n.ctx, n.db, n.env, u.ID, map[string]string{"草稿保留几天？": "7 天"}, "phone"); !strings.Contains(out, "一样") {
		t.Fatal(out)
	}
	out, err := Rechoose(n.ctx, n.db, n.env, u.ID, map[string]string{"草稿保留几天？": "30 天"}, "phone")
	if err != nil || !strings.Contains(out, "交上来后，马上按新的回答重出") {
		t.Fatalf("%s %v", out, err)
	}
	n.deliver(id, designV1, "01-members.png", "02-invite.png")
	w := n.state(id, "ready")
	if w.Step.Round != 3 {
		t.Fatalf("not redone: %+v", w.Step)
	}
	src, _ := readSource(n, w)
	if !strings.Contains(src, "从「7 天」改成「30 天」") {
		t.Fatalf("source %s", src)
	}
	if out, _ := Rechoose(n.ctx, n.db, n.env, u.ID, map[string]string{"草稿保留几天？": "7 天"}, "phone"); !strings.Contains(out, "已经改选过") {
		t.Fatal(out)
	}

	// The version in already: redone at once.
	id2 := n.need("草稿 2")
	n.deliver(id2, askRec)
	u2 := (*cards)[1].Use
	n.deliver(id2, designV1, "01-members.png", "02-invite.png")
	n.state(id2, "pending")
	out, _ = Rechoose(n.ctx, n.db, n.env, u2.ID, map[string]string{"草稿保留几天？": "30 天"}, "console")
	if !strings.Contains(out, "现在按新的回答重出") {
		t.Fatal(out)
	}
	if w := n.state(id2, "ready"); w.Step.Round != 3 {
		t.Fatalf("not redone at once: %+v", w.Step)
	}
}

// 关口开关也算交给它定的：列出来，收回就是打开开关。
func TestGateItems(t *testing.T) {
	n := newNeedFx(t, false)
	n.gates(false, false)
	v, err := DelegateState(n.ctx, n.db, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, g := range v.Gates {
		found = found || (g.TeamID == n.team.ID && g.Gate == "design")
	}
	if !found {
		t.Fatalf("gates %+v", v.Gates)
	}
	if out, _ := TakeBackGate(n.ctx, n.db, n.team.ID, "design"); !strings.Contains(out, "收回了") {
		t.Fatal(out)
	}
	if g, _ := GatesOf(n.ctx, n.db, n.team.ID); !g.Design {
		t.Fatal("gate still off")
	}
}

func readSource(n *needFx, w *Work) (string, error) {
	b, err := os.ReadFile(filepath.Join(n.env.Handoff, sourceOf(w)))
	return string(b), err
}
