package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	carddingtalk "agentrelay/internal/card/dingtalk"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
)

// held makes the fixture's channel know clientA's secret without Receive.
func (f *fixture) held() {
	f.t.Helper()
	f.ch.Hold(clientA, secretA)
	f.t.Cleanup(func() { f.ch.Release(clientA) })
}

// TestTokenIsCachedAndRefreshed: one access token serves the sends until 5
// minutes before expireIn says it expires; then a new one is asked for; a
// token the platform calls invalid is fetched again and the request sent
// once more; wrong credentials are ErrBadCredentials.
func TestTokenIsCachedAndRefreshed(t *testing.T) {
	f := newFixture(t)
	f.held()
	ctx := context.Background()
	send := func(text string) {
		t.Helper()
		if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: convA, Text: text}); err != nil {
			t.Fatalf("send %q: %v", text, err)
		}
	}
	send("一")
	send("二")
	if n := f.srv.TokenRequests(); n != 1 {
		t.Fatalf("token requests %d, want 1", n)
	}
	f.clock.Advance(7200*time.Second - tokenMargin - time.Second)
	send("三")
	if n := f.srv.TokenRequests(); n != 1 {
		t.Fatalf("token requests before the margin %d, want 1", n)
	}
	f.clock.Advance(2 * time.Second)
	send("四")
	if n := f.srv.TokenRequests(); n != 2 {
		t.Fatalf("token requests after the margin %d, want 2", n)
	}
	f.srv.InvalidateTokens()
	send("五")
	if n := f.srv.TokenRequests(); n != 3 {
		t.Fatalf("token requests after the platform refused the token %d, want 3", n)
	}
	if n := len(f.srv.Messages()); n != 5 {
		t.Fatalf("%d messages sent, want 5 (the refused request is not counted)", n)
	}
	for _, r := range f.srv.Requests() {
		if r.Token == "" {
			t.Fatalf("request %s %s without a token", r.Method, r.Path)
		}
	}
	// expireIn 0: kept a minute, not asked for on every send.
	f.srv.SetExpireIn(0)
	f.srv.InvalidateTokens()
	send("六")
	send("七")
	if n := f.srv.TokenRequests(); n != 4 {
		t.Fatalf("token requests with expireIn 0: %d, want 4", n)
	}
	if err := f.ch.CheckCredentials(ctx, clientA, "wrong-secret"); !errors.Is(err, ErrBadCredentials) {
		t.Fatalf("wrong secret: %v", err)
	}
	if err := f.ch.CheckCredentials(ctx, clientA, secretA); err != nil {
		t.Fatalf("right secret: %v", err)
	}
}

// TestCardBodies: SendCard posts internal/card/dingtalk's body as it is
// (StandardCard, the cardBizId, the robot code, the owner's staffId as the
// single-chat receiver) and returns the cardBizId; UpdateCard puts the
// update body with the same cardBizId; an unknown cardBizId is refused
// permanently; a card without its cardBizId is refused here; a new channel
// finds the app of a card by its row.
func TestCardBodies(t *testing.T) {
	f := newFixture(t)
	f.held()
	ctx := context.Background()
	card := im.Card{Title: "正在做", Status: "running", Body: "✓ 在副本里做", Footer: "#3 · 已 20 秒"}
	key := "6f9c2a1e-4b7d-4c3a-9e2f-1a2b3c4d5e6f"
	ref, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: convA, ReplyTo: "msgIgnored", Key: key, Card: card})
	if err != nil || ref != (im.MessageRef{Channel: ID, ID: key}) {
		t.Fatalf("send: %v %v", ref, err)
	}
	want, _ := carddingtalk.SendBody(clientA, staffA, key, card)
	sends := f.srv.Cards()
	if len(sends) != 1 || !bytes.Equal(sends[0].Body, want) {
		t.Fatalf("send body\n%s\nwant\n%s", sends[0].Body, want)
	}
	if c := sends[0]; c.TemplateID != "StandardCard" || c.BizID != key || c.RobotCode != clientA || c.Receiver != `{"userId":"`+staffA+`"}` ||
		c.PullStrategy == nil || *c.PullStrategy {
		t.Fatalf("send %+v", c)
	}
	done := im.Card{Title: "做完了", Status: "done", Body: "**好了**", Footer: "#3 · 40 秒"}
	if err := f.ch.UpdateCard(ctx, ref, done); err != nil {
		t.Fatal(err)
	}
	wantU, _ := carddingtalk.UpdateBody(key, done)
	ups := f.srv.Updates()
	if len(ups) != 1 || !bytes.Equal(ups[0].Body, wantU) {
		t.Fatalf("update body\n%s\nwant\n%s", ups[0].Body, wantU)
	}
	var methods []string
	for _, r := range f.srv.Requests() {
		methods = append(methods, r.Method+" "+r.Path)
	}
	if strings.Join(methods, ",") != "POST "+pathCardSend+",PUT "+pathCardUpdate {
		t.Fatalf("requests %v", methods)
	}
	err = f.ch.UpdateCard(ctx, im.MessageRef{Channel: ID, ID: "unknown-biz-id"}, done)
	var de *Error
	if !errors.As(err, &de) || de.Code != CodeBadBizID || !de.Permanent() || de.RetryAfter() != 0 {
		t.Fatalf("unknown cardBizId: %v", err)
	}
	if _, err := f.ch.SendCard(ctx, im.CardMessage{ChatID: convA, Card: card}); !errors.As(err, &de) || de.Code != CodeNoCardBizID || !de.Permanent() {
		t.Fatalf("no cardBizId: %v", err)
	}
	if err := f.ch.UpdateCard(ctx, im.MessageRef{Channel: "lark", ID: key}, done); !errors.As(err, &de) || de.Code != CodeBadRef {
		t.Fatalf("a Lark reference: %v", err)
	}
	if len(f.srv.Cards()) != 1 {
		t.Fatal("a refused card was sent")
	}
	// After a restart: the card row's chat finds the app.
	f.exec(`INSERT INTO card (channel, kind, platform_id, chat_id, updated_at) VALUES ('dingtalk', 'task', ?, ?, 0)`, key, convA)
	ch2, err := New(Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, OAPIURL: f.srv.URL})
	if err != nil {
		t.Fatal(err)
	}
	defer ch2.Close()
	if err := ch2.UpdateCard(ctx, ref, card); err != nil {
		t.Fatalf("update from a new channel: %v", err)
	}
}

// TestTexts: SendText posts batchSend with the robot code, the owner's
// staffId, sampleText and {"content": …}, and nothing else (the platform
// has no idempotency field: the key is not sent); the reference is the
// processQueryKey; a receiver the platform lists as invalid or filtered
// is a permanent failure, a flow-controlled one a rate limit.
func TestTexts(t *testing.T) {
	f := newFixture(t)
	f.held()
	ctx := context.Background()
	ref, err := f.ch.SendText(ctx, im.TextMessage{ChatID: convA, ReplyTo: "msgIgnored", Key: "key-should-not-travel", Text: "#3 做完了：好了"})
	if err != nil {
		t.Fatal(err)
	}
	msgs := f.srv.Messages()
	if len(msgs) != 1 || ref != (im.MessageRef{Channel: ID, ID: msgs[0].Key}) || ref.ID == "" {
		t.Fatalf("ref %v, messages %+v", ref, msgs)
	}
	var body map[string]any
	if err := json.Unmarshal(msgs[0].Body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body) != 4 || body["robotCode"] != clientA || body["msgKey"] != "sampleText" || body["msgParam"] != `{"content":"#3 做完了：好了"}` {
		t.Fatalf("body %s", msgs[0].Body)
	}
	if u, _ := body["userIds"].([]any); len(u) != 1 || u[0] != staffA {
		t.Fatalf("userIds %v", body["userIds"])
	}
	if bytes.Contains(msgs[0].Body, []byte("key-should-not-travel")) {
		t.Fatal("the key was sent")
	}
	for list, check := range map[string]func(*Error) bool{
		"invalidStaffIdList":  func(e *Error) bool { return e.Code == CodeInvalidStaff && e.Permanent() },
		"filteredStaffIdList": func(e *Error) bool { return e.Code == CodeFilteredStaff && e.Permanent() },
		"flowControlledStaffIdList": func(e *Error) bool {
			return e.Code == CodeFlowControlled && !e.Permanent() && e.RetryAfter() == time.Second
		},
	} {
		f.srv.OTOResult(func(m dingtalktest.OTO) map[string][]string { return map[string][]string{list: m.UserIDs} })
		_, err := f.ch.SendText(ctx, im.TextMessage{ChatID: convA, Text: "x"})
		var de *Error
		if !errors.As(err, &de) || !check(de) {
			t.Errorf("%s: %v", list, err)
		}
	}
	f.srv.OTOResult(nil)
	f.srv.Fail(pathOTOSend, dingtalktest.Failure{Status: 403, Code: "Forbidden.AccessDenied.QpsLimitForAppkeyAndApi"},
		dingtalktest.Failure{Status: 400, Code: "invalidParameter.msgParam.tooLong"}, dingtalktest.Failure{Status: 500, Code: "system.error"})
	for _, want := range []struct {
		perm bool
		wait time.Duration
	}{{false, time.Second}, {true, 0}, {false, 0}} {
		_, err := f.ch.SendText(ctx, im.TextMessage{ChatID: convA, Text: "x"})
		var de *Error
		if !errors.As(err, &de) || de.Permanent() != want.perm || de.RetryAfter() != want.wait {
			t.Errorf("failure %v: permanent %v, wait %v", err, de.Permanent(), de.RetryAfter())
		}
	}
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: "cidUnknown==", Text: "x"}); !errors.Is(err, errNoApp) {
		t.Fatalf("unknown chat: %v", err)
	}
}

// TestDownload: the download code goes with the robot code to
// messageFiles/download; the temporary link is fetched without the access
// token and streams the bytes; an expired code and a dead link are
// im.ErrFileUnavailable, a missing permission im.ErrNoFilePermission.
func TestDownload(t *testing.T) {
	f := newFixture(t)
	f.held()
	ctx := context.Background()
	data := bytes.Repeat([]byte("合成附件"), 1000)
	f.srv.AddFile("dlCode1", dingtalktest.File{Data: data})
	req := im.FileRequest{ChatID: convA, MessageID: "msgF1", Attachment: im.Attachment{Kind: im.AttachmentFile, Name: "a.pdf", ResourceKey: "dlCode1"}}
	rc, err := f.ch.Download(ctx, req)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := io.ReadAll(rc)
	rc.Close()
	if !bytes.Equal(got, data) {
		t.Fatalf("downloaded %d bytes", len(got))
	}
	if d := f.srv.Downloads(); len(d) != 1 || d[0] != (dingtalktest.DownloadRequest{DownloadCode: "dlCode1", RobotCode: clientA}) {
		t.Fatalf("download requests %+v", d)
	}
	if fe := f.srv.Fetches(); len(fe) != 1 || fe[0].Leaked {
		t.Fatalf("fetches %+v", fe)
	}
	req.Attachment.ResourceKey = "dlExpired"
	if _, err := f.ch.Download(ctx, req); !errors.Is(err, im.ErrFileUnavailable) {
		t.Fatalf("expired code: %v", err)
	}
	f.srv.AddFile("dlGone", dingtalktest.File{Status: 404})
	req.Attachment.ResourceKey = "dlGone"
	if _, err := f.ch.Download(ctx, req); !errors.Is(err, im.ErrFileUnavailable) {
		t.Fatalf("dead link: %v", err)
	}
	req.Attachment.ResourceKey = ""
	if _, err := f.ch.Download(ctx, req); !errors.Is(err, im.ErrFileUnavailable) {
		t.Fatalf("no code: %v", err)
	}
	f.srv.DenyDownloads()
	req.Attachment.ResourceKey = "dlCode1"
	if _, err := f.ch.Download(ctx, req); !errors.Is(err, im.ErrNoFilePermission) {
		t.Fatalf("no permission: %v", err)
	}
}

// TestSendFile: an image is uploaded as type image and sent as
// sampleImageMsg with the media_id; a file as type file and sampleFile
// with the media_id, its name and extension; the upload carries the token
// in its query only; empty and oversized data are refused here.
func TestSendFile(t *testing.T) {
	f := newFixture(t)
	f.held()
	ctx := context.Background()
	png := []byte("\x89PNG synthetic")
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: convA, ReplyTo: "ignored", Kind: im.AttachmentImage, Name: "图.png", Data: png}); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF synthetic")
	ref, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: convA, Kind: im.AttachmentFile, Name: "报告.PDF", Data: pdf})
	if err != nil {
		t.Fatal(err)
	}
	ups := f.srv.Uploads()
	if len(ups) != 2 || ups[0].Type != "image" || ups[0].Name != "图.png" || !bytes.Equal(ups[0].Data, png) || ups[0].ContentType != "image/png" ||
		ups[1].Type != "file" || ups[1].Name != "报告.PDF" || !bytes.Equal(ups[1].Data, pdf) {
		t.Fatalf("uploads %+v", ups)
	}
	msgs := f.srv.Messages()
	if len(msgs) != 2 || msgs[0].MsgKey != "sampleImageMsg" || msgs[0].MsgParam != `{"photoURL":"`+ups[0].MediaID+`"}` ||
		msgs[1].MsgKey != "sampleFile" || msgs[1].MsgParam != `{"fileName":"报告.PDF","fileType":"pdf","mediaId":"`+ups[1].MediaID+`"}` {
		t.Fatalf("messages %+v", msgs)
	}
	if ref.ID != msgs[1].Key {
		t.Fatalf("ref %v", ref)
	}
	var de *Error
	for _, m := range []im.FileMessage{{ChatID: convA, Kind: im.AttachmentFile, Name: "空.pdf"},
		{ChatID: convA, Kind: im.AttachmentImage, Name: "大.png", Data: make([]byte, maxImage+1)},
		{ChatID: convA, Kind: "video", Name: "v.mp4", Data: []byte("x")}} {
		if _, err := f.ch.SendFile(ctx, m); !errors.As(err, &de) || !de.Local {
			t.Errorf("%s: %v", m.Name, err)
		}
	}
	if len(f.srv.Uploads()) != 2 {
		t.Fatal("a refused file was uploaded")
	}
	// The old API's token errors fetch a new token and upload once more.
	f.srv.InvalidateTokens()
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: convA, Kind: im.AttachmentFile, Name: "再一次.zip", Data: []byte("zip")}); err != nil {
		t.Fatalf("after the token was refused: %v", err)
	}
	f.srv.Fail(pathMediaUpload, dingtalktest.Failure{Code: "40005", Message: "不合法的文件类型"})
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: convA, Kind: im.AttachmentFile, Name: "a.txt", Data: []byte("t")}); !errors.As(err, &de) || de.Code != "40005" {
		t.Fatalf("refused type: %v", err)
	}
}
