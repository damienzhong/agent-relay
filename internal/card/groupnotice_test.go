package card

import "testing"

// An IDE push to a group has no 在这个会话里继续: only the owner's private
// chat takes it.
func TestIDENoticeInGroupHasNoButton(t *testing.T) {
	f := newFixture(t)
	p := f.n.pen(Lark, "oc_group")
	if c := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, CardID: 9}); len(c.Buttons) != 1 {
		t.Fatalf("private chat: %+v", c.Buttons)
	}
	if c := p.notice(&noticeView{Title: "修登录页", Text: "好了", Page: 1, Pages: 1, CardID: 9, Group: true}); len(c.Buttons) != 0 {
		t.Fatalf("group: %+v", c.Buttons)
	}
}
