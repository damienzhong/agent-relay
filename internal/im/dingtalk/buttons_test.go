package dingtalk

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/card"
	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
)

const tmplA = "4f1c2b9e-0000-4000-8000-synthetic01.schema"

// withTemplate gives the owner's line a card template and runs the card
// renderer on it, the channel's Latest pointing at it.
func (f *fixture) withTemplate() *card.Notifier {
	f.t.Helper()
	f.exec(`UPDATE binding SET card_template_id = ? WHERE id = 7`, tmplA)
	n := f.notifier()
	f.ch.cfg.Latest = n.Latest
	return n
}

func (f *fixture) templateOf(bizID string) string {
	f.t.Helper()
	t, err := cardTemplate(context.Background(), f.db, bizID)
	if err != nil {
		f.t.Fatal(err)
	}
	return t
}

// TestButtonCardsSentAndUpdatedAsInstances: a line with a card template
// gets advanced cards (createAndDeliver with the template, Stream
// callbacks, the robot's private chat of the owner) drawn with buttons,
// and their updates go to PUT /v1.0/card/instances by key; no StandardCard
// is sent.
func TestButtonCardsSentAndUpdatedAsInstances(t *testing.T) {
	f := newFixture(t)
	f.held()
	n := f.withTemplate()
	if !f.ch.CardButtons(convA) || f.ch.CardButtons("cidSomeoneElse==") {
		t.Fatal("CardButtons: want buttons for the owner's chat only")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-1", State: card.VerifyReceived, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	ds := f.srv.Delivers()
	if len(ds) != 1 {
		t.Fatalf("delivers %+v", ds)
	}
	x := ds[0]
	if x.OutTrackID != d.PlatformID || x.TemplateID != tmplA || x.CallbackType != "STREAM" || x.RobotCode != clientA ||
		x.SpaceType != "IM_ROBOT" || x.OpenSpaceID != "dtv1.card//IM_ROBOT."+staffA {
		t.Fatalf("deliver %+v", x)
	}
	if x.Params["btn1_text"] != "收到了" || x.Params["btn1_state"] != "primary" || x.Params["btn2_text"] != "" || x.Params["status"] != "verify" {
		t.Fatalf("params %v", x.Params)
	}
	if f.templateOf(d.PlatformID) != tmplA {
		t.Fatal("the card's template is not recorded")
	}
	if _, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, CardID: d.CardID, VerifyID: "v-1", State: card.VerifyUpdated, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	us := f.srv.InstanceUpdates()
	if len(us) != 1 || us[0].OutTrackID != d.PlatformID || !us[0].ByKey || us[0].Params["title"] != "验通：卡片能更新" {
		t.Fatalf("instance updates %+v", us)
	}
	if len(f.srv.Cards()) != 0 || len(f.srv.Updates()) != 0 {
		t.Fatalf("StandardCard requests: %d sends, %d updates", len(f.srv.Cards()), len(f.srv.Updates()))
	}
}

// TestTemplateRefusedFallsBackOnce: when createAndDeliver refuses the
// template, the same card is sent once as a StandardCard with the button
// turned into a hint, later cards of the app are drawn without buttons,
// and the card's updates use the StandardCard API.
func TestTemplateRefusedFallsBackOnce(t *testing.T) {
	f := newFixture(t)
	f.held()
	f.srv.RefuseTemplate(tmplA)
	n := f.withTemplate()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-1", State: card.VerifyReceived, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	cs := f.srv.Cards()
	if len(cs) != 1 || cs[0].BizID != d.PlatformID || len(f.srv.Delivers()) != 0 {
		t.Fatalf("StandardCards %d, delivers %d", len(cs), len(f.srv.Delivers()))
	}
	if !strings.Contains(cs[0].CardData, "回到引导页看结果") {
		t.Fatalf("the fallback card has no hint: %s", cs[0].CardData)
	}
	if f.templateOf(d.PlatformID) != "" {
		t.Fatal("a refused card keeps its template row")
	}
	if f.ch.CardButtons(convA) {
		t.Fatal("still drawing buttons after the refusal")
	}
	if !strings.Contains(f.log.all(), "param.cardTemplateIdInvalid") {
		t.Fatalf("the refusal's code is not logged: %s", f.log.all())
	}
	if _, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, CardID: d.CardID, VerifyID: "v-1", State: card.VerifyUpdated, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if len(f.srv.Updates()) != 1 || len(f.srv.InstanceUpdates()) != 0 {
		t.Fatalf("updates: %d StandardCard, %d instance", len(f.srv.Updates()), len(f.srv.InstanceUpdates()))
	}
	if len(f.srv.Cards()) != 1 {
		t.Fatalf("the card was sent %d times", len(f.srv.Cards()))
	}
}

// TestButtonTaps: the owner's tap of an enabled button reaches the
// scheduler as the button's Callback, with the binding and a dedup key,
// and is answered with the card's variables; someone else's tap, another
// organization's, a slot without a button and a disabled button do not.
func TestButtonTaps(t *testing.T) {
	f := newFixture(t)
	n := f.withTemplate()
	f.receive()
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	d, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, VerifyID: "v-1", State: card.VerifyUpdated, At: time.Now()})
	if err != nil {
		t.Fatal(err)
	}
	tap := func(tp dingtalktest.Tap) dingtalktest.Ack {
		t.Helper()
		if tp.OutTrackID == "" {
			tp.OutTrackID = d.PlatformID
		}
		a, err := f.srv.PushTap(clientA, tp)
		if err != nil || a.Code != 200 {
			t.Fatalf("tap %+v: %d %v", tp, a.Code, err)
		}
		return a
	}
	owner := dingtalktest.Tap{CorpID: corpA, UserID: staffA, SpaceType: "IM_ROBOT", Slot: "1"}
	for _, x := range []dingtalktest.Tap{
		{CorpID: corpA, UserID: "staff-someone-else", SpaceType: "IM_ROBOT", Slot: "1"},
		{CorpID: "dingcorpother", UserID: staffA, SpaceType: "IM_ROBOT", Slot: "1"},
		{CorpID: corpA, UserID: staffA, SpaceType: "IM_GROUP", Slot: "1"},
		{CorpID: corpA, UserID: staffA, SpaceType: "IM_ROBOT", Slot: "2"},
		{CorpID: corpA, UserID: staffA, SpaceType: "IM_ROBOT"},
		{OutTrackID: "unknown-card", CorpID: corpA, UserID: staffA, SpaceType: "IM_ROBOT", Slot: "1"},
	} {
		tap(x)
	}
	if got := f.got(); len(got) != 0 {
		t.Fatalf("taps that must not count reached the scheduler: %+v", got)
	}
	a := tap(owner)
	f.waitFor("the owner's tap", func() bool { return len(f.got()) == 1 })
	ev := f.got()[0]
	if ev.Kind != im.EventCallback || ev.BindingID != 7 || ev.Callback == nil || *ev.Callback != (im.Callback{Object: im.CallbackVerify, ID: "v-1"}) ||
		!strings.HasPrefix(ev.DedupKey, "im:dingtalk:"+clientA+":") || ev.ChatID != convA {
		t.Fatalf("event %+v", ev)
	}
	var answer struct {
		Response struct {
			CardData struct {
				CardParamMap map[string]string `json:"cardParamMap"`
			} `json:"cardData"`
		} `json:"response"`
	}
	if err := json.Unmarshal([]byte(a.Data), &answer); err != nil || answer.Response.CardData.CardParamMap["btn1_text"] != "收到了" {
		t.Fatalf("answer %q: %v", a.Data, err)
	}
	// The card now shows the button disabled: a tap does nothing.
	if _, err := n.Verify(ctx, card.VerifyCard{Chat: ownerChat, CardID: d.CardID, VerifyID: "v-1", State: card.VerifyDone, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	a = tap(owner)
	if got := f.got(); len(got) != 1 {
		t.Fatalf("a disabled button reached the scheduler: %+v", got[1:])
	}
	if !strings.Contains(a.Data, `"btn1_state":"disabled"`) {
		t.Fatalf("answer of the disabled tap %q", a.Data)
	}
}

// TestParamsAndWithoutButtons covers the advanced card's variables and the
// StandardCard hints of the fallback.
func TestParamsAndWithoutButtons(t *testing.T) {
	c := im.Card{Title: "等你确认：推送", Status: "ask", Body: "要推 ar/1", Footer: "#1", Buttons: []im.Button{
		{Text: "同意", Primary: true, Callback: im.Callback{Object: im.CallbackApproval, ID: "3", Option: im.OptionApprove}},
		{Text: "不同意", Callback: im.Callback{Object: im.CallbackApproval, ID: "3", Option: im.OptionDecline}},
		{Text: "第三个", Callback: im.Callback{Object: im.CallbackTask, ID: "1", Option: im.OptionStop}},
	}}
	p := carddingtalk.Params(c)
	if p["btn1_state"] != "primary" || p["btn2_state"] != "normal" || p["btn2_text"] != "不同意" || p["tag"] != "待确认" || p["tag_color"] != "orange" || len(p) != 10 {
		t.Fatalf("params %v", p)
	}
	w := carddingtalk.WithoutButtons(c)
	if w.Buttons != nil || !strings.HasSuffix(w.Body, "长按这张卡片回复「同意」或「不同意」或「停止」") {
		t.Fatalf("without buttons %+v", w)
	}
	c.Buttons = []im.Button{{Text: "停止", Callback: im.Callback{Object: im.CallbackTask, ID: "1", Option: im.OptionStop}},
		{Text: "已同意", Disabled: true, Callback: im.Callback{Object: im.CallbackApproval, ID: "2", Option: im.OptionApprove}}}
	if w := carddingtalk.WithoutButtons(c); !strings.HasSuffix(w.Body, "长按这张卡片回复「停止」") {
		t.Fatalf("stop only %q", w.Body)
	}
	for in, want := range map[any]int{"1": 1, "2": 2, "3": 0, "x": 0, float64(2): 2, nil: 0} {
		if got := carddingtalk.Slot(map[string]any{"slot": in}); got != want {
			t.Errorf("Slot(%v) = %d, want %d", in, got, want)
		}
	}
}

// An AI team result card has no reply words: on a chat without buttons its
// card says where to do the same on the computer.
func TestWithoutButtonsTeamCard(t *testing.T) {
	c := im.Card{Title: "轻舟账本 · 报表导出验收", Status: "warn", Body: "T-18", Buttons: []im.Button{
		{Text: "查看证据", Callback: im.Callback{Object: im.CallbackTeam, ID: "18", Option: im.OptionEvidence}},
		{Text: "安排补验", Primary: true, Callback: im.Callback{Object: im.CallbackTeam, ID: "18", Option: im.OptionSupplement}},
	}}
	w := carddingtalk.WithoutButtons(c)
	if w.Buttons != nil || !strings.Contains(w.Body, "这个聊天里的卡片没有按钮：查看证据、安排补验请回到电脑") || !strings.Contains(w.Body, "AI 团队 → 协作任务") || strings.Contains(w.Body, "长按") {
		t.Fatalf("team card without buttons %+v", w)
	}
	// The hint names the buttons the card had: no 安排补验 without one.
	c.Buttons = c.Buttons[:1]
	if w := carddingtalk.WithoutButtons(c); !strings.Contains(w.Body, "没有按钮：查看证据请回到电脑") || strings.Contains(w.Body, "补验") {
		t.Fatalf("team card without gaps %q", w.Body)
	}
	// A card with its own body for a chat without buttons shows that one,
	// with no hint added.
	c.Plain = "T-18\n回到电脑在「AI 团队 → 协作任务 → T-18」里看完整报告。"
	if w := carddingtalk.WithoutButtons(c); w.Body != c.Plain || w.Plain != "" || w.Buttons != nil {
		t.Fatalf("plain body %+v", w)
	}
}
