package card

import (
	"fmt"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentrelay/internal/card/dingtalk"
	"agentrelay/internal/card/lark"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// heavyReply is about 60 000 characters that cost the most in a Lark body
// (quotes, backslashes, CJK), with code blocks that run over page ends and
// more tables than one markdown component may hold.
func heavyReply() string {
	var b strings.Builder
	for i := 0; i < 160; i++ {
		fmt.Fprintf(&b, "## 第 %d 节\n", i)
		b.WriteString(strings.Repeat(`引号"和反斜杠\还有<尖括号>`, 8) + "\n")
		if i%10 == 0 {
			b.WriteString("```go\n")
			for j := 0; j < 30; j++ {
				fmt.Fprintf(&b, "fmt.Println(\"第 %d 行\", `%s`)\n", j, strings.Repeat("代码", 10))
			}
			b.WriteString("```\n")
		}
		if i%3 == 0 {
			b.WriteString("| 项目 | 说明 |\n| --- | --- |\n| a | b |\n")
		}
	}
	return b.String()
}

// Guard test: a long reply is cut into pages by lines; each page has at
// most 5000 characters and 4 tables, every Lark body that carries a card
// (send, reply, update) stays within 30 KB, code blocks cut at a page end
// are closed and opened again, the pages are 「#n 续 k/m」, and nothing is
// lost.
func TestLongReplyPagesFitLarkLimits(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 9, 2, "codex")
	reply := heavyReply()
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, ReplyTo: "om_owner", TaskID: taskID, Number: 9, RoundID: roundID,
		Executor: task.Codex, Kind: task.KindGit, State: scheduler.CardDone, Reply: reply,
		Git:     &scheduler.GitStats{Branch: "ar/9/fix"},
		Elapsed: 6*time.Minute + 12*time.Second})
	f.advance(20*time.Second, 250*time.Millisecond)
	calls := f.outs[Lark].ok()
	if len(calls) < 4 {
		t.Fatalf("only %d messages", len(calls))
	}
	var pages []string
	for i, c := range calls {
		for _, body := range bodies(t, c) {
			if len(body) > lark.MaxBodyBytes {
				t.Fatalf("message %d: a Lark body of %d bytes", i, len(body))
			}
		}
		text := c.card.Body
		if i == 0 { // the task card's first page: the reply, before the files note
			text = strings.SplitN(text, "\n\n这一轮没有用文件工具改文件", 2)[0]
		} else if want := fmt.Sprintf("已完成｜续 %d/%d", i+1, len(calls)); c.card.Title != want {
			t.Fatalf("page title %q, want %q", c.card.Title, want)
		} else if c.replyTo != "om_1" {
			t.Fatalf("page %d answers %q, not the task card", i+1, c.replyTo)
		}
		if n := utf8.RuneCountInString(text); n > lark.MaxPageRunes {
			t.Fatalf("page %d has %d characters", i+1, n)
		}
		if n := plainTables(text); n > lark.MaxTables {
			t.Fatalf("page %d has %d tables", i+1, n)
		}
		if strings.Count(text, "```")%2 != 0 {
			t.Fatalf("page %d leaves a code block open", i+1)
		}
		pages = append(pages, text)
	}
	if got, want := content(strings.Join(pages, "\n")), content(larkReply(strings.TrimSpace(reply))); got != want {
		t.Fatalf("pages lost text: got %d characters, want %d", utf8.RuneCountInString(got), utf8.RuneCountInString(want))
	}
}

// bodies are the Lark request bodies that could carry c.
func bodies(t *testing.T, c call) [][]byte {
	t.Helper()
	cb, err := lark.CreateBody("chat-a", c.key, c.card)
	if err != nil {
		t.Fatal(err)
	}
	rb, _ := lark.ReplyBody(c.key, c.card)
	pb, _ := lark.PatchBody(c.card)
	return [][]byte{cb, rb, pb}
}

// content is the text without fence lines: paging adds only those (a
// code block cut at a page end is closed, and opened again on the next).
func content(s string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if lark.OpensFence(l) == "" {
			out = append(out, l)
		}
	}
	return strings.Join(out, "\n")
}

// On DingTalk every card stays within the conservative 2000 characters.
func TestDingTalkPagesFitCardLimit(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(2, 4, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(2), CardID: cardID, TaskID: taskID, Number: 4, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: strings.Repeat("钉钉上每一页不超过两千字。\n", 600),
		Files: []scheduler.FileChange{{Path: "a.md", Change: "added"}}, Elapsed: time.Minute})
	f.advance(30*time.Second, 250*time.Millisecond)
	calls := f.outs[DingTalk].ok()
	if len(calls) < 5 {
		t.Fatalf("only %d cards", len(calls))
	}
	for i, c := range calls {
		if n := dingtalk.Runes(c.card); n > dingtalk.MaxCardRunes {
			t.Fatalf("card %d has %d characters", i, n)
		}
		if len(c.card.Buttons) != 0 {
			t.Fatalf("card %d has buttons on DingTalk", i)
		}
	}
	if first := calls[0].card.Body; strings.Contains(first, "放回") || !strings.Contains(first, "命令改动的文件没有列出") {
		t.Fatalf("the DingTalk done card:\n%s", first)
	}
}

// plainTables counts the tables a page shows as tables: those outside code.
func plainTables(md string) int {
	n, fenced := 0, false
	for _, l := range strings.Split(md, "\n") {
		if strings.HasPrefix(l, "```") {
			fenced = !fenced
			continue
		}
		if !fenced && strings.Contains(l, "| --- | --- |") {
			n++
		}
	}
	return n
}

// kiro-bridge: a reply over 3 pages goes out as its first 3 pages and the
// whole reply as a Markdown file after them, when the channel sends files;
// the task card says where the rest is. A file that cannot be sent is
// listed as not sent, and the card says to read it on the computer.
func TestLongReplySendsWholeReplyAsFile(t *testing.T) {
	for _, fail := range []bool{false, true} {
		f := newFixture(t)
		f.sendsFiles[Lark] = true
		if fail {
			f.outs[Lark].fail = func(c call, _ int) error {
				if c.op == "send_file" {
					return fmt.Errorf("synthetic: upload refused")
				}
				return nil
			}
		}
		taskID, roundID, cardID := f.newTask(1, 9, 2, "codex")
		reply := heavyReply()
		f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, ReplyTo: "om_owner", TaskID: taskID, Number: 9, RoundID: roundID,
			Executor: task.Codex, Kind: task.KindGit, State: scheduler.CardDone, Reply: reply,
			Git: &scheduler.GitStats{Branch: "ar/9/fix"}, Elapsed: time.Minute})
		f.advance(20*time.Second, 250*time.Millisecond)
		var cards, files []call
		for _, c := range f.outs[Lark].snapshot() {
			switch c.op {
			case "send_card":
				if c.err == nil {
					cards = append(cards, c)
				}
			case "send_file":
				files = append(files, c)
			}
		}
		if len(cards) != 3 || cards[2].card.Title != "已完成｜续 3/3" {
			t.Fatalf("fail=%v: %d cards, last %q", fail, len(cards), cards[len(cards)-1].card.Title)
		}
		if len(files) != 1 || files[0].text != "任务9-完整回复.md" || files[0].chatID != "chat-a" ||
			files[0].card.Body != strings.TrimSpace(reply)+"\n" {
			t.Fatalf("fail=%v: files %+v", fail, len(files))
		}
		if !files[0].at.After(cards[2].at) && !files[0].at.Equal(cards[2].at) {
			t.Fatalf("the file went out before the last page")
		}
		last := ""
		for _, c := range f.outs[Lark].ok() {
			if c.ref.ID == "om_1" || c.op == "update_card" {
				last = c.card.Body
			}
		}
		want, not := "回复太长，这里只发前 3 页，完整的回复在后面的文件「任务9-完整回复.md」里。", "没有发送"
		if fail {
			want, not = "没有发送：任务9-完整回复.md：发送失败", "完整的回复在后面的文件"
		}
		if !strings.Contains(last, want) || strings.Contains(last, not) {
			t.Fatalf("fail=%v: task card\n%s", fail, last)
		}
	}
}

// phoneOptions: a reply's 【选项】 line becomes what to reply with on the
// phone; one in a code block stays as it is.
func TestPhoneOptions(t *testing.T) {
	in := "要删 3 个文件吗？\n【选项】删掉这 3 个｜先留着\n\n```\n【选项】不是选项\n```\n【选项】  "
	want := "要删 3 个文件吗？\n可以长按这张卡片回复：删掉这 3 个 / 先留着\n\n```\n【选项】不是选项\n```\n【选项】  "
	if got := phoneOptions(in); got != want {
		t.Fatalf("phoneOptions:\n%q\nwant\n%q", got, want)
	}
	if got := phoneOptions("A|B 不在行首【选项】"); got != "A|B 不在行首【选项】" {
		t.Fatalf("not an options line: %q", got)
	}
	if got := phoneOptions("【选项】照删 | 先别删 |"); got != "可以长按这张卡片回复：照删 / 先别删" {
		t.Fatalf("ascii bars: %q", got)
	}
}
