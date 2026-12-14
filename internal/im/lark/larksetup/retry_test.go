package larksetup

import (
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/setup"
)

// The first message's card update slower than the button's wait (a slow
// network to Lark) is not a failure: the page waits, then the link
// passes. Before, the page said 「卡片没能原地更新」 for good while the card
// on the phone had been updated.
func TestFirstMessageSlowCardUpdate(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	f.p.OpenChat(f.ctx)
	f.push(appA, larktest.MessageEvent(codeMsg("看看这个项目是做什么的")))
	f.waitFor("the card", func() bool { id, _, _ := f.contactCard(); return id != "" })
	// The page's 「是我」 first, then the phone's tap.
	id := f.storeBinding(f.contact())
	if err := f.p.Bound(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	slow := buttonWait + 700*time.Millisecond
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if r.Method == http.MethodPatch {
				time.Sleep(slow)
			}
			return nil
		}
	})
	f.tapContact(owner)
	end := time.Now().Add(slow + 3*time.Second)
	for {
		r, _ := f.p.VerifyStatus(f.ctx, id)
		if fl := r.Failure(); fl != nil {
			t.Fatalf("a slow update failed the link: %s", show(r))
		}
		if r.Passed() {
			break
		}
		if time.Now().After(end) {
			t.Fatalf("still %s", show(r))
		}
		time.Sleep(100 * time.Millisecond)
	}
	if _, _, b := f.contactCard(); !strings.HasPrefix(b, "✓ 是我") {
		t.Fatalf("button %q", b)
	}
}

// Lark refusing the update: the link fails with the code, a 「重试」 button
// and the error for the diagnostics; once Lark takes it, 「重试」 updates
// the card and the link passes.
func TestFirstMessageCardUpdateRefusedThenRetry(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	f.p.OpenChat(f.ctx)
	f.push(appA, larktest.MessageEvent(codeMsg("看看这个项目是做什么的")))
	f.waitFor("the card", func() bool { id, _, _ := f.contactCard(); return id != "" })
	var refuse atomic.Bool
	refuse.Store(true)
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if r.Method == http.MethodPatch && refuse.Load() {
				return &larktest.Failure{Code: 230099, Msg: "Failed to create card content"}
			}
			return nil
		}
	})
	f.tapContact(owner)
	f.waitFor("the phone's tap", func() bool { return f.contact().Phone })
	id := f.storeBinding(f.contact())
	if err := f.p.Bound(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	var fl *setup.Item
	f.waitFor("the failure", func() bool { r, _ := f.p.VerifyStatus(f.ctx, id); fl = r.Failure(); return fl != nil })
	if fl.ID != "card_updated" || fl.Code != CodeCardUpdate || fl.Fix == nil || fl.Fix.Action != "retry" || fl.Fix.Button != "重试" ||
		!strings.Contains(fl.Fix.Text, "230099") || strings.Contains(fl.Fix.Text, "会接着重试") || !strings.Contains(fl.Detail, "230099") {
		t.Fatalf("failure %+v fix %+v", fl, fl.Fix)
	}
	refuse.Store(false)
	if err := f.p.RetryVerify(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	if r, _ := f.p.VerifyStatus(f.ctx, id); r.Failure() != nil {
		t.Fatalf("still failed right after 「重试」: %s", show(r))
	}
	f.waitFor("the link after 「重试」", func() bool { r, _ := f.p.VerifyStatus(f.ctx, id); return r.Passed() })
	if _, _, b := f.contactCard(); !strings.HasPrefix(b, "✓ 是我") {
		t.Fatalf("button %q", b)
	}
}

// The first message's card refused before the binding (a missing scope):
// the page's candidate carries the failure with the scope to copy and
// 「重试」; once the scope is there, 「重试」 sends the card.
func TestFirstMessageCardSendRefusedThenRetry(t *testing.T) {
	f := newFx(t)
	f.configureExisting()
	f.p.OpenChat(f.ctx)
	var refuse atomic.Bool
	refuse.Store(true)
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if r.Method == http.MethodPost && strings.HasPrefix(r.URL.Path, "/open-apis/im/v1/messages") && refuse.Load() {
				return &larktest.Failure{Code: 99991672, Msg: "Access denied"}
			}
			return nil
		}
	})
	f.push(appA, larktest.MessageEvent(codeMsg("看看这个项目是做什么的")))
	f.waitFor("the failure", func() bool { c := f.contact(); return c != nil && c.Fail != nil })
	fl := f.contact().Fail
	if fl.Code != CodeCardSend || fl.Fix == nil || fl.Fix.Action != "retry" || strings.Join(fl.Fix.Copy, ",") != "im:message:send_as_bot" ||
		!strings.Contains(fl.Detail, "99991672") {
		t.Fatalf("failure %+v fix %+v", fl, fl.Fix)
	}
	refuse.Store(false)
	if err := f.p.RetryVerify(f.ctx, 0); err != nil {
		t.Fatal(err)
	}
	f.waitFor("the card after 「重试」", func() bool { id, _, _ := f.contactCard(); return id != "" })
	if c := f.contact(); c.Fail != nil {
		t.Fatalf("failure kept: %+v", c.Fail)
	}
}

// The verification card (the console's 「试一下」) refused: 「重试」 updates
// it again.
func TestVerificationUpdateRefusedThenRetry(t *testing.T) {
	f := newFx(t)
	id := f.bindOwner()
	ch, err := f.p.StartVerify(f.ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	var refuse atomic.Bool
	refuse.Store(true)
	f.srv.With(func(s *larktest.Server) {
		s.Fail = func(r *http.Request, _ []byte) *larktest.Failure {
			if r.Method == http.MethodPatch && refuse.Load() {
				return &larktest.Failure{Code: 230099, Msg: "Failed to create card content"}
			}
			return nil
		}
	})
	f.push(appA, larktest.MessageEvent(codeMsg(ch.Text)))
	var fl *setup.Item
	f.waitFor("the failure", func() bool { r, _ := f.p.VerifyStatus(f.ctx, id); fl = r.Failure(); return fl != nil })
	if fl.ID != "card_updated" || fl.Fix == nil || fl.Fix.Action != "retry" || !strings.Contains(fl.Detail, "230099") {
		t.Fatalf("failure %+v fix %+v", fl, fl.Fix)
	}
	refuse.Store(false)
	if err := f.p.RetryVerify(f.ctx, id); err != nil {
		t.Fatal(err)
	}
	f.waitFor("the update after 「重试」", func() bool {
		r, _ := f.p.VerifyStatus(f.ctx, id)
		return item(r, "card_updated").Status == setup.Pass
	})
}
