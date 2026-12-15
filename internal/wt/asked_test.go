package wt

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// A write from this Mac is asked in the dialog, in the notification chat
// and in the console at once; the first answer counts. Answered in the
// chat: the dialog goes away (its ctx ends) and the request goes out.
// Answered on this Mac: the chat hears it and its card is void. Answered
// in the console: the chat hears that too. Nobody answering is a no, and
// the chat hears it.
func TestWriteFromThisMacIsAskedEverywhere(t *testing.T) {
	needChrome(t)
	srv := fakeSite(t)
	s, _, _ := newService(t)
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var mu sync.Mutex
	var told []string
	asked := make(chan int64, 4)
	dialog := make(chan Verdict, 1) // what the dialog answers; nothing: it waits for its ctx
	dismissed := make(chan struct{}, 4)
	s.cfg.Confirm = func(c context.Context, _ Caller, _ Write) Verdict {
		select {
		case v := <-dialog:
			return v
		case <-c.Done():
			dismissed <- struct{}{}
			return Verdict{Why: "在别处回答了"}
		}
	}
	s.cfg.AskPhone = func(_ context.Context, id int64, w Write) bool { asked <- id; return true }
	s.cfg.TellPhone = func(_ context.Context, text string) { mu.Lock(); told = append(told, text); mu.Unlock() }
	toldNow := func() []string { mu.Lock(); defer mu.Unlock(); return append([]string(nil), told...) }
	act(t, s, map[string]string{"op": "save_site", "id": "intra", "name": "内部系统", "url": srv.URL, "env": EnvNonProd})
	act(t, s, map[string]string{"op": "enable", "value": "1"})
	if err := s.br.withPage(ctx, func(p *page, _ string) error { return p.navigate(ctx, srv.URL+"/login?ok=1") }); err != nil {
		t.Fatal(err)
	}
	write := func() chan Reply {
		out := make(chan Reply, 1)
		go func() {
			out <- s.Do(ctx, Request{Cmd: "fetch", Site: "intra", Path: "/api/save", Method: "PUT", Data: `{"v":1}`}, Caller{})
		}()
		return out
	}

	// Answered in the chat.
	done := write()
	id := <-asked
	waitUntil(t, "the console shows it", 5*time.Second, func() bool { w := s.View(ctx).Writes; return len(w) == 1 && w[0].ID == id })
	if text := s.DecideWrite(id, true, "phone"); !strings.Contains(text, "已允许") {
		t.Fatalf("decide: %q", text)
	}
	if r := <-done; r.Code != ExitOK || !strings.Contains(r.Text, `"method":"PUT"`) {
		t.Fatalf("allowed in the chat: %+v", r)
	}
	select {
	case <-dismissed:
	case <-time.After(5 * time.Second):
		t.Fatal("the dialog stayed")
	}
	if text := s.DecideWrite(id, false, "phone"); !strings.Contains(text, "已经处理过了") {
		t.Fatalf("a second tap: %q", text)
	}
	if len(s.View(ctx).Writes) != 0 || len(toldNow()) != 0 {
		t.Fatalf("after: %+v %q", s.View(ctx).Writes, toldNow())
	}

	// Answered on this Mac first.
	dialog <- Verdict{Why: "主人点了不允许"}
	if r := <-write(); r.Code != ExitRefused || !strings.Contains(r.Text, "不允许") {
		t.Fatalf("declined on this Mac: %+v", r)
	}
	id = <-asked
	waitUntil(t, "the chat hears it", 5*time.Second, func() bool { return len(toldNow()) == 1 })
	if !strings.Contains(toldNow()[0], "电脑上点了「不允许」") || !strings.Contains(toldNow()[0], "PUT "+srv.URL+"/api/save") {
		t.Fatalf("told %q", toldNow())
	}
	if text := s.DecideWrite(id, true, "phone"); !strings.Contains(text, "已经处理过了") {
		t.Fatalf("the void card: %q", text)
	}

	// Answered in the console.
	done = write()
	id = <-asked
	if msg := act(t, s, map[string]string{"op": "decide_write", "id": itoa(id), "value": "decline"}); !strings.Contains(msg, "已拒绝") {
		t.Fatalf("console: %q", msg)
	}
	if r := <-done; r.Code != ExitRefused || !strings.Contains(r.Text, "在控制台点了不允许") {
		t.Fatalf("declined in the console: %+v", r)
	}
	waitUntil(t, "the chat hears it", 5*time.Second, func() bool { return len(toldNow()) == 2 })
	if !strings.Contains(toldNow()[1], "在控制台点了「不允许」") {
		t.Fatalf("told %q", toldNow())
	}

	// Nobody answers.
	IDEWait = 1500 * time.Millisecond
	t.Cleanup(func() { IDEWait = 10 * time.Minute })
	if r := <-write(); r.Code != ExitRefused || !strings.Contains(r.Text, "没有点") {
		t.Fatalf("no answer: %+v", r)
	}
	<-asked
	waitUntil(t, "the chat hears it", 5*time.Second, func() bool { return len(toldNow()) == 3 })
	if !strings.Contains(toldNow()[2], "内没人点，按不允许处理") {
		t.Fatalf("told %q", toldNow())
	}
}

func itoa(n int64) string { return strconv.FormatInt(n, 10) }
