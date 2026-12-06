package scheduler

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/plaincopy"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// schedFiles is the channels' im.Files: downloads by resource key, sends
// recorded. It notes how many tasks existed at each download, to show that
// a new task's files are fetched before the task exists.
type schedFiles struct {
	f       *fixture
	mu      sync.Mutex
	content map[string][]byte
	errs    map[string]error
	tasksAt []int
	sent    []im.FileMessage
}

func (s *schedFiles) Download(_ context.Context, req im.FileRequest) (io.ReadCloser, error) {
	n := s.f.tasks()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.tasksAt = append(s.tasksAt, n)
	if err := s.errs[req.Attachment.ResourceKey]; err != nil {
		return nil, err
	}
	b, ok := s.content[req.Attachment.ResourceKey]
	if !ok {
		return nil, im.ErrFileUnavailable
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func (s *schedFiles) SendFile(_ context.Context, m im.FileMessage) (im.MessageRef, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.sent = append(s.sent, m)
	return im.MessageRef{ID: fmt.Sprintf("file-%d", len(s.sent))}, nil
}

func (s *schedFiles) sends() []im.FileMessage {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]im.FileMessage(nil), s.sent...)
}

// withFiles gives the scheduler a real attachments.Service over fake
// channel file APIs and a stand-in credential screening (private keys).
func (f *fixture) withFiles() *schedFiles {
	f.t.Helper()
	files := &schedFiles{f: f, content: map[string][]byte{}, errs: map[string]error{}}
	svc, err := attachments.New(attachments.Config{Store: f.store, AppData: f.app,
		Files:  func(im.ID) im.Files { return files },
		Screen: func(s string) bool { return strings.Contains(s, "PRIVATE KEY-----") }})
	if err != nil {
		f.t.Fatal(err)
	}
	f.att = svc
	f.s.Close()
	f.s = f.newScheduler()
	return files
}

// observe hands what a run saw to the test.
func observe(ch chan<- executor.Request, next play) play {
	return func(l *live) executor.Result {
		ch <- l.req
		return next(l)
	}
}

func (f *fixture) inbox(t task.TaskInfo) string {
	return filepath.Join(f.app, "inbox", fmt.Sprint(t.Number))
}

// incoming lists the staging directories left.
func (f *fixture) incoming() []string {
	entries, _ := os.ReadDir(filepath.Join(f.app, "incoming"))
	var out []string
	for _, e := range entries {
		out = append(out, e.Name())
	}
	return out
}

// TestAttachmentsReachTheAIReadOnly: a new task's image and file are
// fetched before the task exists, moved into inbox/<n>/ before its first
// run, named in the prompt (the image also as Codex localImage input),
// readable but not writable for the AI, and not in the task branch's
// automatic commit or on the card's file list.
func TestAttachmentsReachTheAIReadOnly(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	files := f.withFiles()
	files.content["img_k"] = []byte("\x89PNG\r\n\x1a\nsynthetic image")
	files.content["doc_k"] = []byte("纪要正文\n")
	seen := make(chan executor.Request, 1)
	verdicts := make(chan []executor.Judgement, 1)
	f.exec[task.Codex].then(observe(seen, func(l *live) executor.Result {
		in := filepath.Join(l.req.Inbox, "x")
		if len(l.req.Images) > 0 {
			in = l.req.Images[0]
		}
		w := l.judge(policy.Action{Kind: policy.KindWrite, Paths: []string{in}})
		r := l.judge(policy.Action{Kind: policy.KindRead, Paths: []string{in}})
		d := l.judge(command("rm " + in))
		verdicts <- []executor.Judgement{w, r, d}
		return writeFile("summary.md", "已看过\n", done("看过了"))(l)
	}))
	ev := f.text(chatA, "看一下这两个附件")
	ev.Attachments = []im.Attachment{{Kind: "image", Name: "白板.png", ResourceKey: "img_k"}, {Kind: "file", Name: "纪要.txt", ResourceKey: "doc_k"}}
	f.send(ev)
	req := <-seen
	r := f.lastRound(chatA)
	t1 := f.taskOf(r)
	img := filepath.Join(f.inbox(t1), fmt.Sprintf("%d-1-白板.png", r))
	doc := filepath.Join(f.inbox(t1), fmt.Sprintf("%d-2-纪要.txt", r))
	if want := "看一下这两个附件\n主人发来了文件：" + img + "（只读）\n主人发来了文件：" + doc + "（只读）"; req.Prompt != want {
		t.Errorf("prompt %q, want %q", req.Prompt, want)
	}
	if len(req.Images) != 1 || req.Images[0] != img || req.Inbox != f.inbox(t1) {
		t.Errorf("images %q inbox %q", req.Images, req.Inbox)
	}
	vs := <-verdicts
	if vs[0].Verdict != executor.Decline || vs[1].Verdict != executor.Accept || vs[2].Verdict != executor.Decline {
		t.Errorf("write, read, rm of the inbox: %+v", vs)
	}
	f.waitRound(r, task.RoundDone)
	for p, want := range map[string]string{img: "\x89PNG\r\n\x1a\nsynthetic image", doc: "纪要正文\n"} {
		if b, err := os.ReadFile(p); err != nil || string(b) != want {
			t.Errorf("%s: %q %v", filepath.Base(p), b, err)
		}
	}
	files.mu.Lock()
	tasksAt := append([]int(nil), files.tasksAt...)
	files.mu.Unlock()
	if len(tasksAt) != 2 || tasksAt[0] != 0 || tasksAt[1] != 0 {
		t.Errorf("tasks at the downloads: %v (the new task's files are staged before it exists)", tasksAt)
	}
	if left := f.incoming(); len(left) != 0 {
		t.Errorf("staging left: %v", left)
	}
	tree := f.git(f.repo, "ls-tree", "-r", "--name-only", t1.Branch)
	if !strings.Contains(tree, "summary.md") || strings.Contains(tree, "白板") || strings.Contains(tree, "纪要") {
		t.Errorf("task branch tree:\n%s", tree)
	}
	end := f.endCard(r)
	if len(end.Files) != 1 || end.Files[0].Path != "summary.md" {
		t.Errorf("card files %+v", end.Files)
	}
	if got := f.count(`SELECT COUNT(*) FROM attachment WHERE round_id=? AND direction='in' AND state='saved'`, r); got != 2 {
		t.Errorf("%d saved attachment rows", got)
	}
	if got := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='file_received' AND decision='saved'`); got != 2 {
		t.Errorf("%d file_received audits", got)
	}
}

// TestAttachmentsNotPutBack: in a plain folder task the owner's file stays
// in the inbox; the changes to put back are the AI's only.
func TestAttachmentsNotPutBack(t *testing.T) {
	f := newFixture(t, "dingtalk", task.Kiro)
	files := f.withFiles()
	files.content["k"] = []byte("附件内容\n")
	f.send(f.text(chatA, "/ws 2"))
	f.exec[task.Kiro].then(writeFile("周报/新.md", "AI 写的\n", done("写好了")))
	ev := f.text(chatA, "按附件改周报")
	ev.Attachments = []im.Attachment{{Kind: "file", Name: "附件.md", ResourceKey: "k"}}
	f.send(ev)
	f.started(task.Kiro)
	r := f.lastRound(chatA)
	f.waitRound(r, task.RoundDone)
	t1 := f.taskOf(r)
	if _, err := os.Stat(filepath.Join(f.inbox(t1), fmt.Sprintf("%d-1-附件.md", r))); err != nil {
		t.Fatalf("inbox file: %v", err)
	}
	end := f.endCard(r)
	if len(end.Files) != 1 || end.Files[0].Path != "周报/新.md" || end.PutBack != task.PutBackOffered {
		t.Errorf("card files %+v put back %q", end.Files, end.PutBack)
	}
	entries, err := plaincopy.Diff(f.s.plainDir(t1.Number))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		if strings.Contains(e.Path, "附件") {
			t.Errorf("the attachment is among the changes to put back: %+v", e)
		}
	}
}

// TestAttachmentRefusalsAndPause: files the platform reports over the
// limit, or the app may not read, are replied with the reason and named as
// not received in the prompt; a message with files only gets the
// attachment prompt; while intake is paused the staged files are dropped.
func TestAttachmentRefusalsAndPause(t *testing.T) {
	f := newFixture(t, "lark", task.Codex)
	files := f.withFiles()
	files.content["ok"] = []byte("ok\n")
	files.errs["perm"] = im.ErrNoFilePermission
	seen := make(chan executor.Request, 1)
	f.exec[task.Codex].then(observe(seen, done("看过了")))
	ev := f.event(chatA, im.EventMessage)
	ev.Attachments = []im.Attachment{{Kind: "image", Name: "大图.png", ResourceKey: "big", Size: attachments.LarkImageMax + 1},
		{Kind: "file", Name: "p.txt", ResourceKey: "perm"}, {Kind: "file", Name: "ok.txt", ResourceKey: "ok"}}
	f.send(ev)
	req := <-seen
	r := f.lastRound(chatA)
	t1 := f.taskOf(r)
	want := attachmentOnlyPrompt + "\n主人发来了文件：" + filepath.Join(f.inbox(t1), fmt.Sprintf("%d-3-ok.txt", r)) + "（只读）" +
		"\n主人发来的文件没有收到：大图.png（" + attachments.ReasonText(attachments.ReasonTooLarge) + "）" +
		"\n主人发来的文件没有收到：p.txt（" + attachments.ReasonText(attachments.ReasonNoPermission) + "）"
	if req.Prompt != want {
		t.Errorf("prompt %q\nwant %q", req.Prompt, want)
	}
	f.eventually("the reply about the files not received", func() bool {
		for _, rep := range f.rec.replies() {
			if rep.Kind == ReplyFilesNotReceived && len(rep.Files) == 2 && rep.Files[0].Reason == attachments.ReasonTooLarge &&
				rep.Files[1].Reason == attachments.ReasonNoPermission && rep.Number == t1.Number {
				return true
			}
		}
		return false
	})
	files.mu.Lock()
	downloads := len(files.tasksAt)
	files.mu.Unlock()
	if downloads != 2 {
		t.Errorf("%d downloads; the oversized image must not be fetched", downloads)
	}
	f.waitRound(r, task.RoundDone)

	f.send(f.text(chatA, "/pause"))
	ev = f.text(chatA, "再看一个")
	ev.Attachments = []im.Attachment{{Kind: "file", Name: "ok.txt", ResourceKey: "ok"}}
	f.send(ev)
	if f.lastReply().Kind != ReplyIntakePaused {
		t.Fatalf("reply %+v", f.lastReply())
	}
	if left := f.incoming(); len(left) != 0 {
		t.Errorf("staging left after a refused message: %v", left)
	}
	if n := f.rounds(); n != 1 {
		t.Errorf("%d rounds", n)
	}
}
