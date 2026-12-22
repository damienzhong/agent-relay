package team

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// P2.3.3 global test (independent): what the first push and 补发 say and
// send in the corners the delivery tests leave out.

// A send that stopped in between (AgentRelay was stopped while a file was
// uploading) is not told to the owner as arrived, and is not sent twice.
func TestGTShareOrphanSendingIsNotClaimedSent(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.deliveredMP4("加一个邀请家人的入口")
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	p := w.Products[0]
	// 01 and 02 arrived before the stop, 03 was in flight.
	for i, m := range p.Media {
		state := "sent"
		if i == 2 {
			state = "sending"
		}
		if _, err := n.db.Exec("INSERT INTO team_resend(task_id,step_id,path,sha256,request,state,at) VALUES(?,?,?,?,?,?,?)",
			id, p.Step, m.File, m.SHA, shareRequest(id, 1, i), state, n.env.now()); err != nil {
			t.Fatal(err)
		}
	}
	phone := &fakePhone{}
	cards, err := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), "")
	if err != nil {
		t.Fatal(err)
	}
	body := cards[0].Body
	if phone.count() != 0 || len(cards) != 1 {
		t.Fatalf("sent again %v, %d cards", phone.got, len(cards))
	}
	if strings.Contains(body, "这一版的原件之前已经发到") || !strings.Contains(body, "没有确认送达") || !strings.Contains(body, "其余原件之前已经发到") {
		t.Fatalf("claims more than it knows:\n%s", body)
	}
	if strings.Contains(body, n.env.Handoff) {
		t.Fatalf("a path of this Mac on the card:\n%s", body)
	}
	// Everything sent before: the plain statement stays.
	n.db.Exec("UPDATE team_resend SET state='sent'")
	cards, _ = ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), "")
	if !strings.Contains(cards[0].Body, "这一版的原件之前已经发到这个私聊了") || phone.count() != 0 {
		t.Fatalf("sent before:\n%s", cards[0].Body)
	}
}

// What a channel says when a file does not arrive may name this Mac's
// folders or carry a secret: neither reaches the phone's cards.
func TestGTShareFailureReasonIsScrubbed(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.deliveredMP4("加一个邀请家人的入口")
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	rc := &Recipient{
		Send: func(_ context.Context, name string, _ []byte, _ string) error {
			return errors.New("open " + filepath.Join(n.env.Handoff, "x", name) + ": denied, token=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB")
		},
	}
	cards, err := ShareProduct(n.ctx, n.db, n.env, card, rc, "")
	if err != nil || len(cards) != 4 {
		t.Fatalf("share %v, %d cards", err, len(cards))
	}
	for _, c := range cards {
		for _, s := range []string{c.Body, c.Plain} {
			if strings.Contains(s, n.env.Handoff) || strings.Contains(s, "ghp_abcdef") {
				t.Fatalf("leak on the card %q:\n%s", c.Kind, s)
			}
		}
	}
	var reason string
	n.db.QueryRow("SELECT reason FROM team_resend LIMIT 1").Scan(&reason)
	if strings.Contains(reason, n.env.Handoff) || strings.Contains(reason, "ghp_abcdef") {
		t.Fatalf("stored reason %q", reason)
	}
	// The same on 重新发送原件.
	env := n.env
	env.Phone = rc
	_, text, _, err := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 1), "evt-gt-scrub")
	if err != nil || strings.Contains(text, n.env.Handoff) || strings.Contains(text, "ghp_abcdef") || !strings.Contains(text, "没有成功") {
		t.Fatalf("resend answer %v %q", err, text)
	}
}

// A picture the first push did not send (an SVG may carry script, a name
// like a credential file's) never leaves, neither with the card nor on a
// tap; the others still go.
func TestGTShareRefusesTypeAndCredentialName(t *testing.T) {
	n := newNeedFx(t, false)
	id, w := n.approved("加一个邀请家人的入口")
	os.WriteFile(filepath.Join(w.Snapshot, "src", "invite.go"), []byte("package export // V1\n"), 0o600)
	body := strings.Replace(devText(1, "新增邀请入口"), "03-flow.avi", "03-flow.mp4", 1)
	body = strings.Replace(body, "| 03 | 邀请流程录屏 | 03-flow.mp4 | 真实运行 |\n",
		"| 03 | 邀请流程录屏 | 03-flow.mp4 | 真实运行 |\n| 04 | 图标 | 04-logo.svg | 模拟 |\n| 05 | 配置 | id_rsa.png | 模拟 |\n", 1)
	n.deliver(id, body, "01-members.png", "02-invite.png", "03-flow.mp4", "04-logo.svg", "id_rsa.png")
	w = n.state(id, "pending")
	if len(w.Products) != 1 || len(w.Products[0].Media) != 5 {
		t.Fatalf("media %+v", w.Products)
	}
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	phone := &fakePhone{}
	rc := phone.rcpt(0)
	rc.Refuse = func(name, kind string) string {
		if strings.HasPrefix(name, "id_rsa") {
			return "的文件名像密钥或凭据文件"
		}
		return ""
	}
	cards, err := ShareProduct(n.ctx, n.db, n.env, card, rc, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range phone.got {
		if strings.Contains(s, "svg") || strings.Contains(s, "id_rsa") {
			t.Fatalf("sent %v", phone.got)
		}
	}
	if phone.count() != 3 || len(cards) != 1 || !strings.Contains(cards[0].Body, "SVG") || !strings.Contains(cards[0].Body, "像密钥或凭据") {
		t.Fatalf("got %v:\n%s", phone.got, cards[0].Body)
	}
	env := n.env
	env.Phone = rc
	for file := 4; file <= 5; file++ {
		if _, text, _, err := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, file), "evt-gt-refuse-"+string(rune('a'+file))); err != nil || !(strings.Contains(text, "没有发送") || strings.Contains(text, "不能发到手机")) {
			t.Fatalf("file %d: %v %q", file, err, text)
		}
	}
	if phone.count() != 3 {
		t.Fatalf("a tap sent %v", phone.got)
	}
}

// After a failure, whatever changed before the owner's 补发 stops it: the
// file replaced, the channel's limit lower, the delivery now saying
// something like a credential.
func TestGTResendRechecksEverything(t *testing.T) {
	for _, c := range []struct {
		name   string
		change func(n *needFx, w *Work)
		want   string
	}{
		{"replaced", func(n *needFx, w *Work) {
			os.WriteFile(filepath.Join(n.env.Handoff, w.Products[0].Media[2].File), []byte("换过的录屏"), 0o600)
		}, "改过"},
		{"credential in the delivery", func(n *needFx, w *Work) {
			b, _ := os.ReadFile(w.Products[0].Path)
			os.WriteFile(w.Products[0].Path, append(b, []byte("\ntoken=ghp_abcdefghijklmnopqrstuvwxyz0123456789AB\n")...), 0o600)
		}, "敏感内容"},
		{"over the limit", func(n *needFx, w *Work) {}, "超过手机渠道的上限"},
	} {
		t.Run(c.name, func(t *testing.T) {
			n := newNeedFx(t, false)
			id, w := n.deliveredMP4("加一个邀请家人的入口")
			card, _ := ProductCard(n.ctx, n.db, n.env, id)
			phone := &fakePhone{fail: map[string]int{"03-flow.mp4": 1}}
			if cards, err := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), ""); err != nil || len(cards) != 2 {
				t.Fatalf("share %v %d", err, len(cards))
			}
			before := phone.count()
			c.change(n, w)
			env := n.env
			if c.name == "over the limit" {
				env.Phone = phone.rcpt(5)
			} else {
				env.Phone = phone.rcpt(0)
			}
			_, text, _, err := PhoneAction(n.ctx, n.db, env, id, ResendOption(1, 3), "evt-gt-"+c.name[:3])
			if err != nil || !strings.Contains(text, c.want) || phone.count() != before {
				t.Fatalf("%v %q (sent %v)", err, text, phone.got)
			}
			if strings.Contains(text, n.env.Handoff) {
				t.Fatalf("path in the answer: %q", text)
			}
		})
	}
}

// A card of an older start than the latest version (or not of this task's
// latest version) sends nothing.
func TestGTShareOnlyTheLatestVersion(t *testing.T) {
	n := newNeedFx(t, false)
	id, _ := n.deliveredMP4("加一个邀请家人的入口")
	card, _ := ProductCard(n.ctx, n.db, n.env, id)
	card.Version = 2
	phone := &fakePhone{}
	if cards, err := ShareProduct(n.ctx, n.db, n.env, card, phone.rcpt(0), ""); err != nil || len(cards) != 1 || phone.count() != 0 {
		t.Fatalf("%v %d cards, sent %v", err, len(cards), phone.got)
	}
	var rows int
	n.db.QueryRow("SELECT COUNT(*) FROM team_resend").Scan(&rows)
	if rows != 0 {
		t.Fatalf("%d claims", rows)
	}
}
