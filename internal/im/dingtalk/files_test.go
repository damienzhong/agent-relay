package dingtalk

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"agentrelay/internal/attachments"
	"agentrelay/internal/im"
	"agentrelay/internal/im/dingtalk/dingtalktest"
	"agentrelay/internal/task"
)

// TestAttachmentsThroughTheChannel: internal/attachments stages a DingTalk
// message's files through the channel: a file it can have is saved as it
// is; an expired download code and a refused download are refusals the
// owner is told about (the message's text goes on as usual: the router
// gets it whatever happened to the files).
func TestAttachmentsThroughTheChannel(t *testing.T) {
	f := newFixture(t)
	f.held()
	data := []byte("%PDF synthetic attachment")
	f.srv.AddFile("dlGood", dingtalktest.File{Data: data})
	appData := filepath.Join(t.TempDir(), "app")
	att, err := attachments.New(attachments.Config{Store: task.New(f.db, f.clock.Now), AppData: appData,
		Files: func(im.ID) im.Files { return f.ch }})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	refs := []im.Attachment{{Kind: im.AttachmentFile, Name: "合同.pdf", ResourceKey: "dlGood"}, {Kind: im.AttachmentImage, ResourceKey: "dlExpired"}}
	staged := att.Stage(ctx, attachments.StageJob{Channel: ID, ChatID: convA, MessageID: "msgA1", Refs: refs})
	if len(staged.Refused) != 1 || staged.Refused[0].Reason != attachments.ReasonUnavailable {
		t.Fatalf("refused %+v", staged.Refused)
	}
	var m struct {
		Staging string `json:"staging"`
		Files   []struct {
			Staged string `json:"staged"`
		} `json:"files"`
	}
	if err := json.Unmarshal([]byte(staged.Manifest), &m); err != nil || m.Staging == "" || len(m.Files) != 2 || m.Files[0].Staged == "" {
		t.Fatalf("manifest %s: %v", staged.Manifest, err)
	}
	got, err := os.ReadFile(filepath.Join(appData, "incoming", m.Staging, m.Files[0].Staged))
	if err != nil || !bytes.Equal(got, data) {
		t.Fatalf("staged file %q: %v", got, err)
	}
	f.srv.DenyDownloads()
	staged = att.Stage(ctx, attachments.StageJob{Channel: ID, ChatID: convA, MessageID: "msgA2", Refs: refs[:1]})
	if len(staged.Refused) != 1 || staged.Refused[0].Reason != attachments.ReasonNoPermission {
		t.Fatalf("refused without permission %+v", staged.Refused)
	}
	if text := attachments.ReasonText(attachments.ReasonUnavailable); !strings.Contains(text, "拿不到") {
		t.Fatalf("the reply for an unavailable file: %q", text)
	}
}
