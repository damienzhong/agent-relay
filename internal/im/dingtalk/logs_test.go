package dingtalk

import (
	"context"
	"fmt"
	"net"
	"strings"
	"testing"

	"github.com/open-dingtalk/dingtalk-stream-sdk-go/logger"

	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
)

// TestLogsHoldNoWebhookOrToken: the session webhook of received messages,
// the app secret and the access tokens appear in no log line, no event and
// no error text: not on receiving, dropping, connecting with a wrong
// secret, failing to upload (the token is in that request's URL) or to
// fetch a download link; the SDK's own logger is silenced.
func TestLogsHoldNoWebhookOrToken(t *testing.T) {
	fastTimers(t)
	f := newFixture(t)
	f.receive()
	webhook := "synthetic-webhook-9c1e"
	f.push(ownerMsg("msgL1", "正常的一条"))
	other := ownerMsg("msgL2", "别人的")
	other.SenderStaffID = "staff-someone-else"
	f.push(other)
	f.waitFor("the event", func() bool { return len(f.got()) == 1 })
	var texts []string
	for _, ev := range f.got() {
		texts = append(texts, fmt.Sprintf("%#v", ev))
	}
	in := ParseMessage(clientA, ownerMsg("msgL3", "x").JSON())
	texts = append(texts, fmt.Sprintf("%#v", in))

	ctx := context.Background()
	if _, err := f.ch.SendText(ctx, im.TextMessage{ChatID: convA, Text: "x"}); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	dead := "http://" + ln.Addr().String()
	ln.Close()
	// An upload whose old API domain does not answer: the request URL has
	// the access token in its query.
	ch, err := New(Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, OAPIURL: dead, Logf: f.log.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer ch.Close()
	ch.Hold(clientA, secretA)
	_, err = ch.SendFile(ctx, im.FileMessage{ChatID: convA, Kind: im.AttachmentFile, Name: "a.pdf", Data: []byte("%PDF")})
	if err == nil {
		t.Fatal("the upload to a dead domain succeeded")
	}
	texts = append(texts, err.Error())
	// A download link that does not answer.
	f.srv.AddFile("dlL", dingtalktest.File{Data: []byte("x")})
	ch2, err := New(Config{DB: f.db, Secrets: f.kc, BaseURL: f.srv.URL, OAPIURL: f.srv.URL, Logf: f.log.Logf})
	if err != nil {
		t.Fatal(err)
	}
	defer ch2.Close()
	ch2.Hold(clientA, secretA)
	f.srv.Fail(pathFileDownload, dingtalktest.Failure{Status: 400, Code: "invalidParameter.robotCode.downloadCode", Message: "下载码有误 " + webhook})
	_, err = ch2.Download(ctx, im.FileRequest{ChatID: convA, Attachment: im.Attachment{ResourceKey: "dlL"}})
	texts = append(texts, err.Error())
	// A connection with a wrong secret.
	f.ch.Hold("dingsyntheticclientb", "synthetic-wrong-secret-b")
	f.waitFor("the wrong secret refused", func() bool { return f.ch.Status("dingsyntheticclientb").Code == ConnBadCredentials })
	// The SDK's logger is the silent one.
	logger.GetLogger().Errorf("raw frame %s", webhook)
	logger.GetLogger().Debugf("[wire] %s %s", secretA, webhook)

	all := f.log.all() + "\n" + strings.Join(texts, "\n")
	for _, bad := range []string{webhook, "sendBySession", secretA, "synthetic-wrong-secret-b", "synthetic-token-", "Signature=", "access_token="} {
		if strings.Contains(all, bad) {
			t.Errorf("%q in the logs or errors:\n%s", bad, all)
		}
	}
	if !strings.Contains(f.log.all(), "connection online") || !strings.Contains(f.log.all(), "bad_credentials") {
		t.Fatalf("the logs lack the states and codes:\n%s", f.log.all())
	}
}
