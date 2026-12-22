package team

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// fakePhone is the owner's private chat of the tests (the stand-in
// channel): what it received, and the files it refuses once.
type fakePhone struct {
	mu   sync.Mutex
	got  []string
	fail map[string]int
}

func (f *fakePhone) rcpt(limit int64) *Recipient {
	return &Recipient{
		Send: func(_ context.Context, name string, data []byte, kind string) error {
			f.mu.Lock()
			defer f.mu.Unlock()
			if f.fail[name] > 0 {
				f.fail[name]--
				return errors.New("上传超时")
			}
			f.got = append(f.got, name+" "+kind)
			return nil
		},
		Limit: func(string) int64 { return limit },
	}
}

func (f *fakePhone) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.got)
}

// deliveredMP4 is version 1 with two screenshots and an MP4 recording.
func (n *needFx) deliveredMP4(goal string) (int64, *Work) {
	n.t.Helper()
	id, w := n.approved(goal)
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	n.deliver(id, strings.Replace(devText(1, "新增邀请入口"), "03-flow.avi", "03-flow.mp4", 1), "01-members.png", "02-invite.png", "03-flow.mp4")
	return id, n.state(id, "pending")
}

// P2.3.3 04A/04D: the version's files go with the product card to the
// owner's verified private chat, each its delivered original; a file the
// channel does not take gets its own card, and 重新发送原件 sends only it,
// once, after checking the recipient, the version and the digest again.
// No AI, no model credits.
func TestProductShare(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.deliveredMP4("加一个邀请家人的入口")
	card, err := ProductCard(n.ctx, n.db, n.env, id)
	if err != nil {
		t.Fatal(err)
	}
	// No confirmed recipient: nothing is sent, the card says why.
	cards, err := ShareProduct(n.ctx, n.db, n.env, card, nil, "接收通知的私聊还没有完成本人验证")
	if err != nil || len(cards) != 1 || !strings.Contains(cards[0].Body, "还没有完成本人验证，没有发到手机") {
		t.Fatalf("no recipient %v %+v", err, cards)
	}
	var rows int
	n.db.QueryRow("SELECT COUNT(*) FROM team_resend").Scan(&rows)
	if rows != 0 {
		t.Fatalf("%d sends without a recipient", rows)
	}
	// The recording does not arrive: the card says so, and its own card
	// offers 重新发送原件 for it alone.
	phone := &fakePhone{fail: map[string]int{"03-flow.mp4": 1}}
	cards, err = ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), "")
	if err != nil || len(cards) != 2 {
		t.Fatalf("share %v %+v", err, cards)
	}
	if !strings.Contains(cards[0].Body, "已把 2 张截图发到这个私聊") || !strings.Contains(cards[0].Body, "邀请流程录屏」没有送达") {
		t.Fatalf("card:\n%s", cards[0].Body)
	}
	rc := cards[1]
	if rc.Kind != "resend" || rc.Version != 1 || rc.File != 3 || !strings.Contains(rc.Body, "录屏没有送达") || !strings.Contains(rc.Body, "不会重新调用 AI") || !strings.Contains(rc.Body, "上传超时") {
		t.Fatalf("resend card %+v", rc)
	}
	if phone.count() != 2 || phone.got[0] != "01-members.png image/png" {
		t.Fatalf("phone got %v", phone.got)
	}
	// Posting the card again (a restart) sends nothing again.
	if again, _ := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), ""); phone.count() != 2 || len(again) != 2 {
		t.Fatalf("again: %v, %d cards", phone.got, len(again))
	}
	// 重新发送原件 without a confirmed recipient for this tap: nothing.
	opt := ResendOption(1, 3)
	if _, text, _, err := PhoneAction(n.ctx, n.db, n.env, id, opt, "evt-resend-0"); err != nil || !strings.Contains(text, "没有补发") || phone.count() != 2 {
		t.Fatalf("no recipient %q %v", text, err)
	}
	env := n.env
	env.Phone, env.PhoneWhy = nil, "这个按钮不是在接收通知的私聊里点的"
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, opt, "evt-resend-0b"); !strings.Contains(text, "不是在接收通知的私聊") {
		t.Fatalf("other chat %q", text)
	}
	// Taps at once from the confirmed chat: one send of that file only.
	env.Phone = phone.rcpt(0)
	var wg sync.WaitGroup
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, _, _, err := PhoneAction(n.ctx, n.db, env, id, opt, "evt-resend-"+string(rune('a'+i))+"-tap"); err != nil {
				t.Error(err)
			}
		}(i)
	}
	wg.Wait()
	if phone.count() != 3 || phone.got[2] != "03-flow.mp4 video/mp4" {
		t.Fatalf("resent %v", phone.got)
	}
	_, text, _, _ := PhoneAction(n.ctx, n.db, env, id, opt, "evt-resend-later")
	if !strings.Contains(text, "已经发到手机了") || phone.count() != 3 {
		t.Fatalf("again %q", text)
	}
	// A screenshot already sent is not sent again by 重新发送原件.
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 2), "evt-resend-pic"); !strings.Contains(text, "已经发到手机了") || phone.count() != 3 {
		t.Fatalf("picture again %q", text)
	}
	// A file that is not this version's, or a version that is not one.
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 9), "evt-resend-9"); !strings.Contains(text, "找不到这个附件") {
		t.Fatalf("no such file %q", text)
	}
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(4, 1), "evt-resend-v4"); !strings.Contains(text, "找不到这个附件") {
		t.Fatalf("no such version %q", text)
	}
	// 查看成品 now says the originals are in the chat.
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, DesignOption(PhonePreview, 1), "evt-preview"); !strings.Contains(text, "3 个原件已经发到这个私聊") {
		t.Fatalf("preview %q", text)
	}
	var runs int
	n.db.QueryRow("SELECT COUNT(*) FROM team_run").Scan(&runs)
	if runs != 0 {
		t.Fatalf("sending files dispatched %d runs", runs)
	}
}

// A file changed after delivery, over the channel's limit, or a delivery
// with something like a credential: not sent, seen on the Mac. A send
// that never got an answer (AgentRelay stopped in between) may be sent
// again by the owner's tap after a while, not at once.
func TestProductShareRefuses(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.deliveredMP4("加一个邀请家人的入口")
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	os.WriteFile(filepath.Join(n.env.Handoff, w.Products[0].Media[0].File), []byte("换过的图"), 0o600)
	phone := &fakePhone{}
	cards, _ := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(10), "")
	body := cards[0].Body
	if phone.count() != 0 || !strings.Contains(body, "在交付后被替换了，没有发送") || !strings.Contains(body, "超过手机渠道的上限") || len(cards) != 1 {
		t.Fatalf("refused %v:\n%s", phone.got, body)
	}
	if strings.Contains(body, n.env.Handoff) {
		t.Fatalf("a path of this Mac on the card:\n%s", body)
	}
	// A send left without an answer.
	step := w.Products[0].Step
	rel := w.Products[0].Media[1].File
	n.db.Exec("INSERT INTO team_resend(task_id,step_id,path,sha256,request,state,at) VALUES(?,?,?,?,?,'sending',?)", id, step, rel, w.Products[0].Media[1].SHA, "x-stale-0001", n.env.now())
	env := n.env
	env.Phone = phone.rcpt(0)
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 2), "evt-stale-1"); !strings.Contains(text, "正在发送") || phone.count() != 0 {
		t.Fatalf("fresh sending %q", text)
	}
	n.db.Exec("UPDATE team_resend SET at=at-? WHERE path=?", staleSend.Milliseconds()+1, rel)
	if _, text, _, _ := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 2), "evt-stale-2"); !strings.Contains(text, "已补发") || phone.count() != 1 {
		t.Fatalf("stale sending %q", text)
	}
	// A delivery with something like a credential: no file leaves.
	m := newNeedFx(t, false)
	id2, w2 := m.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w2.Snapshot, "x.go"), []byte("package x\n"), 0o600)
	m.deliver(id2, strings.Replace(devText(1, "新增邀请入口"), "新增邀请入口", "用 token=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB 调了接口", 1), "01-members.png", "02-invite.png")
	c2, _ := ProductCard(m.ctx, m.db, m.env, id2)
	p2 := &fakePhone{}
	cards, _ = ShareProduct(m.ctx, m.db, m.env, c2, p2.rcpt(0), "")
	if p2.count() != 0 || !strings.Contains(cards[0].Body, "敏感内容") {
		t.Fatalf("sensitive: %v\n%s", p2.got, cards[0].Body)
	}
}

func TestResendOption(t *testing.T) {
	if o := ResendOption(2, 3); o != "resend-v2-3" {
		t.Fatal(o)
	}
	for _, bad := range []string{"resend-v0-1", "resend-v2-0", "resend-v2", "resend-v2-3x", "pass-v2-3"} {
		if _, _, ok := ParseResendOption(bad); ok {
			t.Errorf("%s parsed", bad)
		}
	}
}
