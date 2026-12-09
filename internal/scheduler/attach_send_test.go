package scheduler

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/task"
)

// TestSendFilesTheReplyNames: the guard list of task 13 end to end. The
// AI's final reply names files with 【文件】/【图片】 lines; a symbolic link to
// a synthetic credential file, a path whose middle component is a symbolic
// link, a FIFO, a path outside the copy, a file over the limit, a file
// named .env and a text file holding a synthetic private key are refused
// and listed on the done card's intent; the copy's regular file and the
// inbox's image are sent as replies under the task card. The card's reply
// no longer has the lines; audit has kinds and sizes only.
func TestSendFilesTheReplyNames(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	files := f.withFiles()
	files.content["photo"] = []byte("\x89PNG\r\n\x1a\n\x00synthetic photo")
	outside := filepath.Join(f.root, "outside")
	secret := filepath.Join(outside, "token")
	f.writeTo(secret, "synthetic-credential\n")
	f.send(f.text(chatA, "/ws 2"))
	f.exec[task.Codex].then(func(l *live) executor.Result {
		c := l.req.Workspace
		write := func(name, content string) string {
			p := filepath.Join(c, name)
			if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
				panic(err)
			}
			return p
		}
		report := write("report.txt", "本周完成三项\n")
		env := write(".env", "PORT=1\n")
		key := write("key-notes.txt", "备忘\n-----BEGIN OPENSSH PRIVATE KEY-----\nc3ludGhldGlj\n-----END OPENSSH PRIVATE KEY-----\n")
		big := filepath.Join(c, "big.bin")
		bf, _ := os.Create(big)
		bf.Truncate(attachments.LarkFileMax + 1)
		bf.Close()
		fifo := filepath.Join(c, "pipe")
		syscall.Mkfifo(fifo, 0o600)
		link := filepath.Join(c, "token-link")
		os.Symlink(secret, link)
		os.Symlink(outside, filepath.Join(c, "linked"))
		photo := l.req.Images[0]
		reply := strings.Join([]string{
			"做完了。",
			"【文件】" + report,
			"【图片】" + photo,
			"【文件】" + link,
			"【文件】" + filepath.Join(c, "linked", "token"),
			"【文件】" + fifo,
			"【文件】" + secret,
			"【文件】" + big,
			"【文件】" + env,
			"【文件】" + key,
			"有问题再说。",
		}, "\n")
		return executor.Result{Outcome: executor.Succeeded, Reply: reply}
	})
	ev := f.text(chatA, "整理一下，附图")
	ev.Attachments = []im.Attachment{{Kind: "image", Name: "photo.png", ResourceKey: "photo"}}
	f.send(ev)
	f.started(task.Codex)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	end := f.endCard(r)
	if end.Reply != "做完了。\n有问题再说。" {
		t.Errorf("card reply %q", end.Reply)
	}
	want := []attachments.Refusal{
		{Name: "token-link", Kind: "file", Reason: attachments.ReasonSymlink},
		{Name: "token", Kind: "file", Reason: attachments.ReasonSymlink},
		{Name: "pipe", Kind: "file", Reason: attachments.ReasonNotRegular},
		{Name: "token", Kind: "file", Reason: attachments.ReasonOutside},
		{Name: "big.bin", Kind: "file", Reason: attachments.ReasonTooLarge},
		{Name: ".env", Kind: "file", Reason: attachments.ReasonCredentialName},
		{Name: "key-notes.txt", Kind: "file", Reason: attachments.ReasonCredentialContent},
	}
	if fmt.Sprint(end.NotSent) != fmt.Sprint(want) {
		t.Errorf("not sent\n got  %+v\n want %+v", end.NotSent, want)
	}
	sent := files.sends()
	owner := ev.MessageID // under the owner's message, next to the result message (task 29)
	if len(sent) != 2 || sent[0].Name != "report.txt" || string(sent[0].Data) != "本周完成三项\n" || sent[0].ReplyTo != owner ||
		sent[1].Kind != "image" || sent[1].ReplyTo != owner || !strings.HasSuffix(string(sent[1].Data), "synthetic photo") ||
		sent[0].ChatID != "chat-a" {
		t.Errorf("sent %+v (owner's message %s)", sent, owner)
	}
	for _, m := range sent {
		if strings.Contains(string(m.Data), "synthetic-credential") || strings.Contains(string(m.Data), "PRIVATE KEY") {
			t.Errorf("refused content went out in %s", m.Name)
		}
	}
	if got := f.str(`SELECT group_concat(state || ':' || reason, ',') FROM (SELECT state, reason FROM attachment
		WHERE round_id=? AND direction='out' ORDER BY id)`, r); got != "sent:,sent:,refused:symlink,refused:symlink,refused:not_regular,refused:outside,refused:too_large,refused:credential_name,refused:credential_content" {
		t.Errorf("out rows %s", got)
	}
	rows, _ := f.db.Query(`SELECT COALESCE(target, '') FROM audit_event WHERE event_type IN ('file_sent', 'file_received')`)
	defer rows.Close()
	n := 0
	for rows.Next() {
		var target string
		rows.Scan(&target)
		n++
		for _, name := range []string{"report", "photo", "token", "pipe", "big", ".env", "key-notes"} {
			if strings.Contains(target, name) {
				t.Errorf("audit target %q has %q", target, name)
			}
		}
	}
	if n != 10 {
		t.Errorf("%d file audits", n)
	}
}

// Files the reply names are sent whatever the round's final status
// (R5.14, owner's decision 12): a round that failed still hands over its
// partial file.
func TestFilesOfAFailedRoundAreSent(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	files := f.withFiles()
	f.send(f.text(chatA, "/ws 2"))
	f.exec[task.Codex].then(func(l *live) executor.Result {
		p := filepath.Join(l.req.Workspace, "partial.txt")
		if err := os.WriteFile(p, []byte("已写的一半\n"), 0o644); err != nil {
			panic(err)
		}
		return executor.Result{Outcome: executor.Failed, Reply: "写到一半出错了。\n【文件】" + p}
	})
	f.send(f.text(chatA, "写一半"))
	f.started(task.Codex)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundNotDone+"/"+task.ReasonFailed)
	f.eventually("the partial file is sent", func() bool { return len(files.sends()) == 1 })
	if got := files.sends()[0]; got.Name != "partial.txt" || string(got.Data) != "已写的一半\n" {
		t.Errorf("sent %+v", got)
	}
}
