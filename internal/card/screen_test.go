package card

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// Synthetic credentials: none is a real key or token.
const (
	keyHeader  = "-----BEGIN OPENSSH PRIVATE KEY-----"
	keyBody1   = "b3BlbnNzaC1rZXktdjEAAAAABG5vbmUAAAAEbm9uZQAAAAAAAAABAAAAMwAAAAtzc2gtZW"
	keyBody2   = "QyNTUxOQAAACBzeW50aGV0aWMtdGVzdC1rZXktbm90LXJlYWwtYXQtYWxsAAAAKHN5bnRo"
	keyFooter  = "-----END OPENSSH PRIVATE KEY-----"
	ghpToken   = "ghp_SyntheticToken0123456789abcdefABCD"
	appSecret  = "Synth3ticLarkAppS3cret-NotReal-0042"
	secretFrag = "Synth3ticLarkAppS3cret"
)

var syntheticKey = strings.Join([]string{keyHeader, keyBody1, keyBody2, keyFooter}, "\n")

// longReply is a final reply of several pages on either platform with the
// synthetic private key, the ghp_ token and the app secret's raw value
// spread through it, so that some of them fall on page ends.
func longReply() string {
	var b strings.Builder
	for i := 0; i < 64; i++ {
		fmt.Fprintf(&b, "第 %d 段：这一段说明改了什么、为什么这样改，以及接下来要注意的地方，内容只是为了占位。\n", i)
		b.WriteString(strings.Repeat("补充说明的文字，用来把这一段撑长一些。", 6) + "\n")
		switch i % 4 {
		case 0:
			b.WriteString(syntheticKey + "\n")
		case 1:
			b.WriteString("用了令牌 " + ghpToken + " 访问接口。\n")
		case 2:
			b.WriteString("配置里的密钥是 " + appSecret + "，已经写进去了。\n")
		case 3:
			b.WriteString("```\nexport GH=" + ghpToken + "\n" + syntheticKey + "\n```\n")
		}
	}
	b.WriteString("【文件】/synthetic/copy/" + appSecret + ".txt\n")
	return b.String()
}

func forbidden(s string) string {
	d := decode(s)
	for _, bad := range []string{keyHeader, keyBody1, keyBody2, ghpToken, secretFrag, "ghp_Synthetic"} {
		if strings.Contains(d, bad) {
			return bad
		}
	}
	return ""
}

// Guard test (design「数据模型」出站文字分页后逐页凭据筛查): a final reply
// with a synthetic private key, a ghp_ token and the app secret's raw
// value is paged, and no outbound message carries any of them; neither do
// the other cards and replies of the round, nor what the card table keeps.
func TestRepliesNeverCarryCredentials(t *testing.T) {
	for _, b := range []int64{1, 2} {
		f := newFixture(t)
		f.secrets = []string{appSecret}
		taskID, roundID, cardID := f.newTask(b, 7, 1, "kiro")
		chat := chatFor(b)
		steps := []string{"读了 " + appSecret + " 所在的配置", "用 " + ghpToken + " 拉了代码"}
		f.notify(scheduler.TaskCard{Chat: chat, CardID: cardID, ReplyTo: "om_owner", TaskID: taskID, Number: 7, RoundID: roundID,
			Executor: task.Kiro, Kind: task.KindPlain, State: scheduler.CardRunning, Steps: steps, Waiting: "上传 " + appSecret,
			Stop: true, Elapsed: 30 * time.Second})
		approval := f.card(b, task.CardApproval, taskID)
		f.notify(scheduler.ApprovalCard{Chat: chat, CardID: approval, ApprovalID: 1, TaskID: taskID, Number: 7, State: "pending",
			Summary: "上传到网络服务（curl " + ghpToken + "）", RuleID: "ask.upload", ExpiresAt: f.clock.Now().Add(30 * time.Minute)})
		f.notify(scheduler.TaskCard{Chat: chat, CardID: cardID, TaskID: taskID, Number: 7, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardDone, Reply: longReply(), Files: []scheduler.FileChange{{Path: "keys/" + appSecret + ".pem", Change: "added"}, {Path: "notes.txt", Change: "modified"}},
			Skipped: []string{"上传 " + ghpToken}, Elapsed: 3 * time.Minute, Credits: 1.5})
		reminder := f.card(b, task.CardReminder, taskID)
		f.notify(scheduler.Reminder{Chat: chat, CardID: reminder, TaskID: taskID, Number: 7, RoundID: roundID, Done: true,
			Conclusion: "密钥 " + appSecret + " 已经换好"},
			scheduler.Reply{Chat: chat, ReplyTo: "om_owner", Kind: scheduler.ReplySessions, Text: "会话里有 " + ghpToken},
			scheduler.Reply{Chat: chat, ReplyTo: "om_owner", Kind: scheduler.ReplySessions, Sessions: &scheduler.SessionList{
				Executor: "Kiro", Text: "1. 换 " + appSecret, Items: []scheduler.SessionItem{{N: 1, ID: "s-1", Title: "换 " + appSecret,
					Workspace: "keys-" + ghpToken, When: "今天 10:00"}}}})
		if _, err := f.n.IDENotice(context.Background(), IDENotice{Chat: chat, Session: "s-1", Title: "换 " + appSecret,
			Conclusion: longReply()}); err != nil {
			t.Fatal(err)
		}
		// IDENotice returns while Run goes on; the fake clock must not move
		// before Run has armed its timer (it would be armed past its
		// deadline and nothing would move the clock to it).
		f.settle()
		f.advance(30*time.Second, 500*time.Millisecond)
		calls := f.outs[chat.Channel].ok()
		pages := 0
		for _, c := range calls {
			if strings.Contains(c.card.Title, "续") {
				pages++
			}
			for _, s := range c.texts() {
				if bad := forbidden(s); bad != "" {
					t.Fatalf("%s: %s carries %q:\n%s", chat.Channel, c.op, bad, s)
				}
			}
		}
		if pages < 2 {
			t.Fatalf("%s: the reply was not paged (%d continuation pages)", chat.Channel, pages)
		}
		rows, err := f.db.Query(`SELECT content FROM card`)
		if err != nil {
			t.Fatal(err)
		}
		for rows.Next() {
			var content string
			rows.Scan(&content)
			if bad := forbidden(content); bad != "" {
				t.Fatalf("%s: card.content keeps %q", chat.Channel, bad)
			}
		}
		rows.Close()
		var shown string
		for _, c := range calls {
			shown += decode(c.card.Body) + c.text
		}
		if !strings.Contains(shown, "[已隐藏]") || !strings.Contains(shown, "第 63 段") {
			t.Fatalf("%s: the reply did not arrive whole, screened", chat.Channel)
		}
	}
}

// The screening also covers the AI's markup: a Lark tag in the reply is
// shown, not acted on.
func TestLarkReplyTagsAreShownNotActedOn(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 3, 1, "codex")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 3, RoundID: roundID, Executor: task.Codex,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "提醒大家 <at id=all></at> 看一下，`a <b` 不变\n```\n<font color='red'>x</font>\n```"})
	body := f.outs[Lark].ok()[0].card.Body
	if strings.Contains(body, "<at id=all>") || !strings.Contains(body, "&#60;at id=all>") {
		t.Fatalf("the tag was not neutralized: %q", body)
	}
	if !strings.Contains(body, "`a <b`") || !strings.Contains(body, "<font color='red'>x</font>") {
		t.Fatalf("code was changed: %q", body)
	}

}
