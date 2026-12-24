package team

import (
	"strings"
	"testing"
)

// 固定词：暂停、继续、取消在本机直接做，同一条消息重复送达不再做；进度只读；先做让
// 它排到可开始的最前面。
func TestFixedWords(t *testing.T) {
	n := newNeedFx(t, false)
	a := n.need("在家庭账本里加一个邀请家人的入口。")
	b := n.need("账本首页加一个本月预算条。")
	n.state(a, "ready")
	n.state(b, "ready")
	ids, _ := Ready(n.ctx, n.db)
	if len(ids) != 2 || ids[0] != a {
		t.Fatalf("ready %v", ids)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, b, WordFirst, "ev-1", ""); err != nil || !strings.Contains(text, "插队") {
		t.Fatalf("first %q %v", text, err)
	}
	if ids, _ = Ready(n.ctx, n.db); ids[0] != b {
		t.Fatalf("after first %v", ids)
	}
	if _, text, _ := DoWord(n.ctx, n.db, n.env, b, WordFirst, "ev-2", ""); !strings.Contains(text, "已经排在前面") {
		t.Fatalf("first again %q", text)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordPause, "ev-3", ""); err != nil || !strings.Contains(text, "已暂停") {
		t.Fatalf("pause %q %v", text, err)
	}
	n.state(a, "paused")
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordPause, "ev-3", ""); !strings.Contains(text, "已经暂停") {
		t.Fatalf("pause again %q", text)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordProgress, "ev-4", ""); err != nil || !strings.Contains(text, T(a)) || !strings.Contains(text, "没有调用 AI") {
		t.Fatalf("progress %q %v", text, err)
	}
	if _, _, err := DoWord(n.ctx, n.db, n.env, a, WordResume, "ev-5", ""); err != nil {
		t.Fatal(err)
	}
	if w := n.get(a); w.State == "paused" {
		t.Fatalf("resume %s", w.State)
	}
	if _, text, err := DoWord(n.ctx, n.db, n.env, a, WordCancel, "ev-6", ""); err != nil || !strings.Contains(text, "已取消") {
		t.Fatalf("cancel %q %v", text, err)
	}
	n.state(a, "cancelled")
	if _, text, _ := DoWord(n.ctx, n.db, n.env, a, WordResume, "ev-7", ""); !strings.Contains(text, "已经取消") {
		t.Fatalf("after cancel %q", text)
	}
	if err := RecordCard(n.ctx, n.db, "om_1", b, 1); err != nil {
		t.Fatal(err)
	}
	if id, _ := CardTask(n.ctx, n.db, "om_1"); id != b {
		t.Fatalf("card task %d", id)
	}
	if id, _ := CardTask(n.ctx, n.db, "om_2"); id != 0 {
		t.Fatalf("unknown card %d", id)
	}
}

func T(id int64) string { return Code(id) }
