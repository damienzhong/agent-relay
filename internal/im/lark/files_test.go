package lark

import (
	"bytes"
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/attachments"
	"agentrelay/internal/im"
	"agentrelay/internal/im/lark/larktest"
	"agentrelay/internal/task"
)

// Download asks for the message resource with the message ID and the key,
// type image for images and file for files, and streams the bytes.
func TestDownloadMessageResource(t *testing.T) {
	f := newFixture(t)
	img, doc := []byte("\x89PNG synthetic image"), []byte("%PDF synthetic")
	f.srv.With(func(s *larktest.Server) {
		s.Resources["om_in_1/img_v2_1"] = larktest.Resource{Type: "image", Data: img}
		s.Resources["om_in_1/file_v2_1"] = larktest.Resource{Type: "file", Data: doc}
	})
	ctx := context.Background()
	for key, want := range map[string][]byte{"img_v2_1": img, "file_v2_1": doc} {
		kind := im.AttachmentFile
		if strings.HasPrefix(key, "img") {
			kind = im.AttachmentImage
		}
		rc, err := f.ch.Download(ctx, im.FileRequest{ChatID: chatA, MessageID: "om_in_1", Attachment: im.Attachment{Kind: kind, ResourceKey: key}})
		if err != nil {
			t.Fatalf("%s: %v", key, err)
		}
		got, _ := io.ReadAll(rc)
		rc.Close()
		if !bytes.Equal(got, want) {
			t.Fatalf("%s: %q", key, got)
		}
	}
	_, _, _, reqs := f.srv.Snapshot()
	got := map[string]bool{}
	for _, r := range reqs {
		got[r.Method+" "+r.Path+"?"+r.Query] = true
	}
	for _, want := range []string{"GET /open-apis/im/v1/messages/om_in_1/resources/img_v2_1?type=image",
		"GET /open-apis/im/v1/messages/om_in_1/resources/file_v2_1?type=file"} {
		if !got[want] {
			t.Fatalf("requests %+v, missing %s", reqs, want)
		}
	}
}

// Guard test: without the scope the platform asks for, Download says
// im.ErrNoFilePermission; a file the platform does not give is
// im.ErrFileUnavailable.
func TestDownloadRefusals(t *testing.T) {
	f := newFixture(t)
	f.srv.With(func(s *larktest.Server) {
		s.Resources["om_in_2/img_noperm"] = larktest.Resource{Code: CodeScopeMissing}
		s.Resources["om_in_2/file_merged"] = larktest.Resource{Code: 234043}
		s.Resources["om_in_2/file_big"] = larktest.Resource{Code: 234037}
	})
	ctx := context.Background()
	get := func(key string) error {
		_, err := f.ch.Download(ctx, im.FileRequest{ChatID: chatA, MessageID: "om_in_2", Attachment: im.Attachment{Kind: im.AttachmentFile, ResourceKey: key}})
		return err
	}
	if err := get("img_noperm"); !errors.Is(err, im.ErrNoFilePermission) {
		t.Fatalf("no scope: %v", err)
	}
	for _, key := range []string{"file_merged", "file_big", "file_absent"} {
		if err := get(key); !errors.Is(err, im.ErrFileUnavailable) {
			t.Fatalf("%s: %v", key, err)
		}
	}
}

// Guard test: missing im:resource, the owner is told and pointed back to
// the setup page: the attachments service refuses the file with
// no_permission, whose text names the setup page.
func TestMissingResourceScopeIsToldToTheOwner(t *testing.T) {
	f := newFixture(t)
	f.srv.With(func(s *larktest.Server) {
		s.Resources["om_in_3/img_noperm"] = larktest.Resource{Code: CodeScopeMissing}
	})
	att, err := attachments.New(attachments.Config{Store: task.New(f.db, f.clock.Now), AppData: filepath.Join(t.TempDir(), "app"),
		Files: func(im.ID) im.Files { return f.ch }})
	if err != nil {
		t.Fatal(err)
	}
	staged := att.Stage(context.Background(), attachments.StageJob{Channel: ID, ChatID: chatA, MessageID: "om_in_3",
		Refs: []im.Attachment{{Kind: im.AttachmentImage, ResourceKey: "img_noperm"}}})
	if len(staged.Refused) != 1 || staged.Refused[0].Reason != attachments.ReasonNoPermission {
		t.Fatalf("refused %+v", staged.Refused)
	}
	if text := attachments.ReasonText(attachments.ReasonNoPermission); !strings.Contains(text, "引导页") {
		t.Fatalf("the reply %q does not point to the setup page", text)
	}
}

// SendFile uploads first (an image as image_type message; a file with its
// file_type and file_name), then sends the image or file message as a
// reply under the task card; empty and oversized data are refused here.
func TestSendFileUploadsThenSends(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: chatA, ReplyTo: "om_task_card", Kind: im.AttachmentImage, Name: "chart.png",
		Data: []byte("\x89PNG synthetic")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: chatA, ReplyTo: "om_task_card", Kind: im.AttachmentFile, Name: "报告.pdf",
		Data: []byte("%PDF synthetic")}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.ch.SendFile(ctx, im.FileMessage{ChatID: chatA, Kind: im.AttachmentFile, Name: "notes.txt", Data: []byte("plain")}); err != nil {
		t.Fatal(err)
	}
	msgs, _, ups, _ := f.srv.Snapshot()
	if len(ups) != 3 || ups[0].Kind != "image" || ups[0].FileType != "message" || ups[1].FileType != "pdf" || ups[1].FileName != "报告.pdf" ||
		ups[2].FileType != "stream" || !bytes.Equal(ups[1].Data, []byte("%PDF synthetic")) {
		t.Fatalf("uploads %+v", ups)
	}
	if len(msgs) != 3 || msgs[0].MsgType != "image" || msgs[0].ReplyTo != "om_task_card" || msgs[0].Content != `{"image_key":"`+ups[0].Key+`"}` ||
		msgs[1].MsgType != "file" || msgs[1].Content != `{"file_key":"`+ups[1].Key+`"}` || msgs[2].ChatID != chatA || msgs[2].ReplyTo != "" {
		t.Fatalf("messages %+v", msgs)
	}
	for _, m := range []im.FileMessage{
		{ChatID: chatA, Kind: im.AttachmentFile, Name: "empty.txt"},
		{ChatID: chatA, Kind: im.AttachmentImage, Name: "huge.png", Data: make([]byte, 10<<20+1)},
		{ChatID: chatA, Kind: im.AttachmentFile, Name: "huge.bin", Data: make([]byte, 30<<20+1)},
	} {
		if _, err := f.ch.SendFile(ctx, m); err == nil {
			t.Fatalf("%s was sent", m.Name)
		}
	}
	if _, _, ups, _ := f.srv.Snapshot(); len(ups) != 3 {
		t.Fatal("a refused file was uploaded")
	}
}
