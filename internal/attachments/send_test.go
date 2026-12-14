package attachments

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

const syntheticKey = "-----BEGIN OPENSSH PRIVATE KEY-----\nc3ludGhldGljIGtleSBub3QgcmVhbA==\n-----END OPENSSH PRIVATE KEY-----\n"

// TestSendChecks: the guard list of task 13. A symbolic link to a
// synthetic credential file, a path whose middle component is a symbolic
// link, a FIFO, paths outside the copy and inbox (another task's inbox,
// "..", relative), a file over the limit, a file named .env and a text
// file holding a synthetic private key are all refused and listed with
// the reason; the copy's regular file and the inbox's image are sent as
// replies under the task card, with the bytes that were checked.
func TestSendChecks(t *testing.T) {
	e := newTenv(t)
	secret := e.write(filepath.Join(e.outside, "credentials-store", "token"), "synthetic-secret\n")
	report := e.write(filepath.Join(e.ws, "out", "report.md"), "# 周报\n本周完成三项。\n")
	img := e.write(filepath.Join(e.inbox, "9-1-photo.png"), "\x89PNG\r\n\x1a\n\x00\x00synthetic")
	link := filepath.Join(e.ws, "token-link.txt")
	if err := os.Symlink(secret, link); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Dir(secret), filepath.Join(e.ws, "linked")); err != nil {
		t.Fatal(err)
	}
	fifo := filepath.Join(e.ws, "pipe")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	big := filepath.Join(e.ws, "big.bin")
	f, err := os.Create(big)
	if err != nil {
		t.Fatal(err)
	}
	f.Truncate(LarkFileMax + 1) // sparse
	f.Close()
	env := e.write(filepath.Join(e.ws, ".env"), "PORT=1\n")
	keyText := e.write(filepath.Join(e.ws, "notes.txt"), "备忘\n"+syntheticKey)
	otherInbox := e.write(filepath.Join(e.app, "inbox", "5", "x.txt"), "other task\n")

	lines := []string{
		"做完了，文件如下：",
		"【文件】" + report,
		"【图片】" + img,
		"【文件】" + link,
		"【文件】" + filepath.Join(e.ws, "linked", "token"),
		"【文件】" + fifo,
		"【文件】" + secret,
		"【文件】" + otherInbox,
		"【文件】" + e.ws + "/../../outside/credentials-store/token",
		"【文件】out/report.md",
		"【文件】" + big,
		"【文件】" + env,
		"【文件】" + keyText,
		"【文件】" + filepath.Join(e.ws, "missing.txt"),
		"【文件】" + filepath.Join(e.ws, "out"),
		"有问题再说。",
	}
	res, err := e.svc.Send(e.ctx, SendJob{Channel: "lark", ChatID: "chat-a", TaskID: testTask, Number: testNumber, RoundID: testRound,
		Workspace: e.ws, Inbox: e.inbox, ReplyTo: "om_card_7", Reply: strings.Join(lines, "\n")})
	if err != nil {
		t.Fatal(err)
	}
	if res.Reply != "做完了，文件如下：\n有问题再说。" {
		t.Errorf("reply %q", res.Reply)
	}
	want := map[string]string{
		"token-link.txt": ReasonSymlink,
		"token":          "", // three different paths end in token: checked below in order
		"pipe":           ReasonNotRegular,
		"x.txt":          ReasonOutside,
		"report.md":      ReasonNotAbsolute,
		"big.bin":        ReasonTooLarge,
		".env":           ReasonCredentialName,
		"notes.txt":      ReasonCredentialContent,
		"missing.txt":    ReasonMissing,
		"out":            ReasonNotRegular,
	}
	var tokens []string
	for _, r := range res.NotSent {
		if r.Name == "token" {
			tokens = append(tokens, r.Reason)
			continue
		}
		if w, ok := want[r.Name]; !ok || w != r.Reason {
			t.Errorf("not sent %+v", r)
		}
		if ReasonText(r.Reason) == "" {
			t.Errorf("no text for %s", r.Reason)
		}
	}
	if strings.Join(tokens, ",") != ReasonSymlink+","+ReasonOutside+","+ReasonOutside {
		t.Errorf("the three token paths: %v", tokens)
	}
	if len(res.NotSent) != 12 {
		t.Errorf("%d not sent: %+v", len(res.NotSent), res.NotSent)
	}
	_, sent := e.files.snapshot()
	if len(res.Sent) != 2 || len(sent) != 2 {
		t.Fatalf("sent %+v / %d messages", res.Sent, len(sent))
	}
	if sent[0].Name != "report.md" || sent[0].Kind != "file" || string(sent[0].Data) != "# 周报\n本周完成三项。\n" ||
		sent[0].ReplyTo != "om_card_7" || sent[0].ChatID != "chat-a" {
		t.Errorf("first send %+v", sent[0])
	}
	if sent[1].Name != "9-1-photo.png" || sent[1].Kind != "image" || !strings.HasSuffix(string(sent[1].Data), "synthetic") {
		t.Errorf("second send %+v", sent[1])
	}
	for _, m := range sent {
		if strings.Contains(string(m.Data), "synthetic-secret") || strings.Contains(string(m.Data), "PRIVATE KEY") {
			t.Errorf("a refused file's content went out in %s", m.Name)
		}
	}
	rows := e.rows()
	if len(rows) != 14 || rows[0] != "out/file/sent//workspace/out/report.md" || rows[1] != "out/image/sent//inbox/9-1-photo.png" ||
		rows[2] != "out/file/refused/symlink/" {
		t.Errorf("rows\n%s", strings.Join(rows, "\n"))
	}
	audit := e.allAudit()
	for _, n := range []string{"report", "photo", "token", "pipe", "notes", ".env", "big.bin", "missing.txt", "周报"} {
		if strings.Contains(audit, n) {
			t.Errorf("audit has %q:\n%s", n, audit)
		}
	}
	if a := e.audits(); a[0] != "file_sent/file size="+strconv.Itoa(len("# 周报\n本周完成三项。\n"))+"/sent/" || a[2] != "file_sent/file size=0/refused/symlink" {
		t.Errorf("audit %q", a)
	}
}

// Without credential screening text files are held back (binary files
// still go); without the channel's file API nothing is sent; an upload the
// platform refuses is listed; more than MaxSendPerRound are cut.
func TestSendFallbacks(t *testing.T) {
	e := newTenv(t)
	txt := e.write(filepath.Join(e.ws, "a.txt"), "plain text\n")
	bin := e.write(filepath.Join(e.ws, "b.bin"), "\x00\x01\x02")
	e.svc.cfg.Screen = nil
	res, err := e.svc.Send(e.ctx, SendJob{Channel: "lark", TaskID: testTask, RoundID: testRound, Workspace: e.ws, Inbox: e.inbox,
		Reply: "【文件】" + txt + "\n【文件】" + bin})
	if err != nil || len(res.NotSent) != 1 || res.NotSent[0].Reason != ReasonNoScreen || len(res.Sent) != 1 || res.Sent[0].Name != "b.bin" {
		t.Fatalf("no screen: %+v %v", res, err)
	}
	res, _ = e.svc.Send(e.ctx, SendJob{Channel: "dingtalk", TaskID: testTask, RoundID: testRound, Workspace: e.ws, Inbox: e.inbox,
		Reply: "【文件】" + bin})
	if len(res.NotSent) != 1 || res.NotSent[0].Reason != ReasonUnavailable {
		t.Errorf("no file API: %+v", res)
	}
	e.files.sendErr = os.ErrDeadlineExceeded
	res, _ = e.svc.Send(e.ctx, SendJob{Channel: "lark", TaskID: testTask, RoundID: testRound, Workspace: e.ws, Inbox: e.inbox,
		Reply: "【文件】" + bin})
	if len(res.NotSent) != 1 || res.NotSent[0].Reason != ReasonUploadFailed {
		t.Errorf("upload failed: %+v", res)
	}
	e.files.sendErr = nil
	var many []string
	for i := 0; i < MaxSendPerRound+2; i++ {
		many = append(many, "【文件】"+bin)
	}
	res, _ = e.svc.Send(e.ctx, SendJob{Channel: "lark", TaskID: testTask, RoundID: testRound, Workspace: e.ws, Inbox: e.inbox,
		Reply: strings.Join(many, "\n")})
	if len(res.Sent) != MaxSendPerRound || len(res.NotSent) != 2 || res.NotSent[0].Reason != ReasonTooMany {
		t.Errorf("too many: %d sent, %+v", len(res.Sent), res.NotSent)
	}
}

// readChecked opens component by component without following links and
// refuses a descriptor that is not the file the checks saw: a directory
// replaced by a symbolic link after lstat, or a file replaced by another.
func TestReadCheckedRefusesSwaps(t *testing.T) {
	e := newTenv(t)
	a := e.write(filepath.Join(e.ws, "d", "a.txt"), "a\n")
	e.write(filepath.Join(e.ws, "d", "b.txt"), "b\n")
	fa, _ := os.Lstat(a)
	if _, reason := readChecked(e.ws, []string{"d", "b.txt"}, fa, 1<<20); reason != ReasonChanged {
		t.Errorf("another file: %q", reason)
	}
	if data, reason := readChecked(e.ws, []string{"d", "a.txt"}, fa, 1<<20); reason != "" || string(data) != "a\n" {
		t.Errorf("the same file: %q %q", data, reason)
	}
	e.write(filepath.Join(e.outside, "a.txt"), "outside\n")
	if err := os.Rename(filepath.Join(e.ws, "d"), filepath.Join(e.ws, "d-moved")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(e.outside, filepath.Join(e.ws, "d")); err != nil {
		t.Fatal(err)
	}
	if _, reason := readChecked(e.ws, []string{"d", "a.txt"}, fa, 1<<20); reason != ReasonSymlink {
		t.Errorf("a directory swapped for a link: %q", reason)
	}
}

// Screenshots of `agentrelay wt shot` go back like the workspace's files;
// without the shots directory they are outside every root.
func TestSendFromWTShots(t *testing.T) {
	e := newTenv(t)
	shots := filepath.Join(e.root, "shots")
	img := e.write(filepath.Join(shots, "logs-qa-1.jpg"), "\xff\xd8\xff jpeg")
	job := SendJob{Channel: "lark", TaskID: testTask, RoundID: testRound, Workspace: e.ws, Inbox: e.inbox, Reply: "看图\n【图片】" + img}
	if res, _ := e.svc.Send(e.ctx, job); len(res.Sent) != 0 || len(res.NotSent) != 1 {
		t.Fatalf("without the shots root: %+v", res)
	}
	e.svc.cfg.Shots = shots
	if res, err := e.svc.Send(e.ctx, job); err != nil || len(res.Sent) != 1 || res.Sent[0].Name != "logs-qa-1.jpg" {
		t.Fatalf("with the shots root: %+v %v", res, err)
	}
}
