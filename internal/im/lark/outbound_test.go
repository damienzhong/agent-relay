package lark

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"
	"time"

	cardlark "agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark/larktest"
)

func taskCard(title string) im.Card {
	return im.Card{Title: title, Status: "running", Body: "✓ 复制了一份「工作资料」，在副本里做\n● 读了文件", Footer: "#3 · Kiro · 已 20 秒",
		Buttons: []im.Button{{Text: "停止", Callback: im.Callback{Object: im.CallbackTask, ID: "3", Option: im.OptionStop}}}}
}

const cardKey = "0b0c2c3e-1d1f-4a9e-8b7a-3c2d1e0f9a8b"

// Guard test: a card goes out as internal/card/lark built it, byte for
// byte (msg_type interactive, card JSON 2.0, update_multi true), with the
// card's key as the uuid: a retry with the same key gives the same
// message and no second one; a reply goes to the reply endpoint; an update
// is a PATCH of PatchBody.
func TestCardBodiesAndUUID(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	c := taskCard("正在做")
	ref, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, Key: cardKey, Card: c})
	if err != nil {
		t.Fatal(err)
	}
	again, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, Key: cardKey, Card: c})
	if err != nil || again != ref || ref.Channel != ID {
		t.Fatalf("retry %v, %v (first %v)", again, err, ref)
	}
	reply, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, ReplyTo: "om_owner_msg", Key: "1b0c2c3e-1d1f-4a9e-8b7a-3c2d1e0f9a8b", Card: c})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.ch.UpdateCard(ctx, ref, taskCard("做完了")); err != nil {
		t.Fatal(err)
	}
	msgs, patches, _, reqs := f.srv.Snapshot()
	if len(msgs) != 2 {
		t.Fatalf("%d messages, want 2 (the retry made none)", len(msgs))
	}
	want, _ := cardlark.CreateBody(chatA, cardKey, c)
	if !bytes.Equal(msgs[0].Body, want) || msgs[0].MsgType != "interactive" || msgs[0].UUID != cardKey || msgs[0].ChatID != chatA {
		t.Fatalf("send body %s\nwant %s", msgs[0].Body, want)
	}
	var content struct {
		Schema string `json:"schema"`
		Config struct {
			UpdateMulti bool `json:"update_multi"`
		} `json:"config"`
	}
	if err := json.Unmarshal([]byte(msgs[0].Content), &content); err != nil || content.Schema != "2.0" || !content.Config.UpdateMulti {
		t.Fatalf("card %s", msgs[0].Content)
	}
	wantReply, _ := cardlark.ReplyBody("1b0c2c3e-1d1f-4a9e-8b7a-3c2d1e0f9a8b", c)
	if !bytes.Equal(msgs[1].Body, wantReply) || msgs[1].ReplyTo != "om_owner_msg" || msgs[1].ID != reply.ID {
		t.Fatalf("reply %+v", msgs[1])
	}
	wantPatch, _ := cardlark.PatchBody(taskCard("做完了"))
	if len(patches) != 1 || patches[0].ID != ref.ID || !bytes.Equal(patches[0].Body, wantPatch) {
		t.Fatalf("patches %+v", patches)
	}
	for _, r := range reqs {
		if !strings.HasPrefix(r.Auth, "Bearer t-synthetic-") {
			t.Fatalf("request without the tenant token: %+v", r)
		}
		if r.Path == "/open-apis/im/v1/messages" && r.Query != "receive_id_type=chat_id" {
			t.Fatalf("send query %q", r.Query)
		}
	}
}

// A text carries its key as the uuid; a reply to a recalled message goes
// out as a new message (same uuid).
func TestTextUUIDAndRecalledReplyTarget(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	key := "2b0c2c3e-1d1f-4a9e-8b7a-3c2d1e0f9a8b"
	ref, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: key, Text: "#3 做完了：<b>改好了</b> & 测过了"})
	if err != nil {
		t.Fatal(err)
	}
	again, _ := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: key, Text: "#3 做完了：<b>改好了</b> & 测过了"})
	if again != ref {
		t.Fatalf("retry %v, first %v", again, ref)
	}
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if strings.HasSuffix(r.URL.Path, "/reply") {
				return &larktest.Failure{Code: CodeRecalled, Msg: "The message is recalled."}
			}
			return nil
		}
	})
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, ReplyTo: "om_recalled", Key: "3b0c", Text: "停下了"}); err != nil {
		t.Fatal(err)
	}
	msgs, _, _, _ := f.srv.Snapshot()
	if len(msgs) != 2 || msgs[0].MsgType != "text" || msgs[0].UUID != key || msgs[0].Content != `{"text":"#3 做完了：<b>改好了</b> & 测过了"}` {
		t.Fatalf("texts %+v", msgs)
	}
	if msgs[1].ReplyTo != "" || msgs[1].ChatID != chatA || msgs[1].UUID != "3b0c" || msgs[1].Content != `{"text":"停下了"}` {
		t.Fatalf("fallback %+v", msgs[1])
	}
}

// Guard test (fake clock): one message gets at most 5 updates a second,
// the sixth is refused here with RetryAfter and sends nothing; a second
// later it goes. The chat gets at most 5 sends a second the same way.
func TestRateLimitsWithFakeClock(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ref, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, Key: cardKey, Card: taskCard("正在做")})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		if err := f.ch.UpdateCard(ctx, ref, taskCard("正在做")); err != nil {
			t.Fatalf("update %d: %v", i+1, err)
		}
	}
	err = f.ch.UpdateCard(ctx, ref, taskCard("正在做"))
	var le *Error
	if !errors.As(err, &le) || !le.Local || le.RetryAfter() <= 0 || le.RetryAfter() > time.Second || le.Permanent() {
		t.Fatalf("sixth update: %v", err)
	}
	_, patches, _, _ := f.srv.Snapshot()
	if len(patches) != 5 {
		t.Fatalf("%d updates reached the platform", len(patches))
	}
	f.clock.Advance(time.Second)
	if err := f.ch.UpdateCard(ctx, ref, taskCard("做完了")); err != nil {
		t.Fatalf("a second later: %v", err)
	}
	// Sends to one chat: the card above was the first of this second.
	f.clock.Advance(time.Second)
	for i := 0; i < 5; i++ {
		if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: "k" + string(rune('a'+i)), Text: "第几条"}); err != nil {
			t.Fatalf("send %d: %v", i+1, err)
		}
	}
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: "kz", Text: "第六条"}); !errors.As(err, &le) || le.RetryAfter() <= 0 {
		t.Fatalf("sixth send: %v", err)
	}
	// The platform's own rate limit answer is RetryAfter too.
	f.clock.Advance(2 * time.Second)
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			return &larktest.Failure{Code: CodeRateLimit, Header: map[string]string{"x-ogw-ratelimit-reset": "3"}}
		}
	})
	err = f.ch.UpdateCard(ctx, ref, taskCard("做完了"))
	if !errors.As(err, &le) || le.Local || le.RetryAfter() != 3*time.Second {
		t.Fatalf("platform rate limit: %v", err)
	}
}

// Guard test: a message this channel sent 14 days ago or more is not
// updated (TooOld, nothing sent); the platform's 230031 for an older
// message is TooOld too.
func TestUpdatesOnlyWithin14Days(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	ref, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, Key: cardKey, Card: taskCard("做完了")})
	if err != nil {
		t.Fatal(err)
	}
	f.clock.Advance(14*24*time.Hour - time.Minute)
	if err := f.ch.UpdateCard(ctx, ref, taskCard("已放回")); err != nil {
		t.Fatalf("within 14 days: %v", err)
	}
	f.clock.Advance(time.Minute)
	err = f.ch.UpdateCard(ctx, ref, taskCard("已放回"))
	var le *Error
	if !errors.As(err, &le) || !le.TooOld() || !le.Local {
		t.Fatalf("after 14 days: %v", err)
	}
	if _, patches, _, _ := f.srv.Snapshot(); len(patches) != 1 {
		t.Fatalf("%d updates sent", len(patches))
	}
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if r.Method == http.MethodPatch {
				return &larktest.Failure{Code: CodeTooOld, Msg: "Message can only be modified within 14 days after sending."}
			}
			return nil
		}
	})
	// A card sent before a restart: known from its card row only.
	f.exec(`INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('lark', 'task', 'om_before_restart', ?, 0)`, chatA)
	err = f.ch.UpdateCard(ctx, im.MessageRef{Channel: ID, ID: "om_before_restart"}, taskCard("已放回"))
	if !errors.As(err, &le) || !le.TooOld() || le.Local {
		t.Fatalf("platform 230031: %v", err)
	}
}

// Guard test: a body over 30 KB is refused here (Permanent), nothing is
// sent; the platform's refusals keep their kind.
func TestBodySizeAndErrorKinds(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	big := taskCard("正在做")
	big.Body = strings.Repeat("长", cardlark.MaxBodyBytes/3+100)
	_, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: chatA, Key: cardKey, Card: big})
	var le *Error
	if !errors.As(err, &le) || !le.Permanent() || le.Code != CodeTooLong {
		t.Fatalf("big card: %v", err)
	}
	if msgs, _, _, _ := f.srv.Snapshot(); len(msgs) != 0 {
		t.Fatal("a big card was sent")
	}
	for code, want := range map[int][3]bool{ // permanent, too old, retry after
		CodeInvalidParam: {true, false, false}, CodeRecalled: {true, false, false}, CodeCardFailed: {true, false, false},
		CodeTooOld: {false, true, false}, CodeRateLimit: {false, false, true}, CodeBeingSent: {false, false, false},
		CodeScopeMissing: {true, false, false}, 500: {false, false, false},
	} {
		e := &Error{Op: "send", Status: 400, Code: code}
		if got := [3]bool{e.Permanent(), e.TooOld(), e.RetryAfter() > 0}; got != want {
			t.Errorf("code %d: %v, want %v", code, got, want)
		}
	}
	if s := (&Error{Op: "send", Code: 230099, Msg: "secret content of the card"}).Error(); strings.Contains(s, "secret") {
		t.Fatalf("Error() carries the platform message: %s", s)
	}
}

// The tenant token is fetched once and reused; when the platform says it
// is invalid, it is fetched again and the request sent once more.
func TestTenantTokenIsRefreshed(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: "k1", Text: "一"}); err != nil {
		t.Fatal(err)
	}
	f.srv.DropTokens()
	f.clock.Advance(time.Second)
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: chatA, Key: "k2", Text: "二"}); err != nil {
		t.Fatalf("after the token was dropped: %v", err)
	}
	msgs, _, _, reqs := f.srv.Snapshot()
	if len(msgs) != 2 {
		t.Fatalf("%d messages", len(msgs))
	}
	if len(reqs) != 3 { // one, the refused try, the retry
		t.Fatalf("%d API requests: %+v", len(reqs), reqs)
	}
}

// A chat no binding has, with two apps known, has no app to send from.
func TestUnknownChat(t *testing.T) {
	f := newFixture(t)
	f.ch.Hold(appB, "secret-b-synthetic")
	f.ch.Hold(appA, secretA)
	if _, err := f.ch.SendText(context.Background(), im.TextMessage{ChatID: "oc_nobody", Text: "?"}); err == nil {
		t.Fatal("sent into a chat of no binding")
	}
}
