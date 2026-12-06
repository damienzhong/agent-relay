package attachments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/im"
)

// TestStageAndReceive: a message's files are downloaded before it is
// routed into a staging directory outside every inbox, then moved into
// inbox/<n>/ as <round>-<seq>-<safe name> when the round starts; refusals
// (over the limit without a download, too large while downloading, no
// permission, not given) are recorded too, and audit has kinds and sizes
// only.
func TestStageAndReceive(t *testing.T) {
	e := newTenv(t)
	e.files.content["img_1"] = []byte("\x89PNG\r\n\x1a\nsynthetic")
	e.files.content["file_2"] = []byte("会议纪要\n")
	e.files.content["big_4"] = make([]byte, LarkFileMax+1)
	e.files.errs["perm_5"] = im.ErrNoFilePermission
	refs := []im.Attachment{
		{Kind: "image", Name: "截图 1.png", ResourceKey: "img_1"},
		{Kind: "file", Name: "../纪要.txt", ResourceKey: "file_2", Size: 13},
		{Kind: "file", Name: "huge.zip", ResourceKey: "huge_3", Size: LarkFileMax + 1},
		{Kind: "file", Name: "big.bin", ResourceKey: "big_4"},
		{Kind: "image", Name: "p.png", ResourceKey: "perm_5"},
		{Kind: "file", Name: "gone.txt", ResourceKey: "gone_6"},
	}
	st := e.svc.Stage(e.ctx, StageJob{Channel: "lark", ChatID: "chat-a", MessageID: "om_1", Refs: refs})
	m, err := decode(st.Manifest)
	if err != nil {
		t.Fatal(err)
	}
	staging := e.svc.stagingPath(m.Staging)
	if staging == "" || !strings.HasPrefix(staging, filepath.Join(e.app, "incoming")+"/") {
		t.Fatalf("staging %q", m.Staging)
	}
	downloads, _ := e.files.snapshot()
	for _, d := range downloads {
		if d.Attachment.ResourceKey == "huge_3" {
			t.Error("a file the platform reports over the limit was downloaded")
		}
		if d.MessageID != "om_1" || d.ChatID != "chat-a" {
			t.Errorf("download request %+v", d)
		}
	}
	wantRefused := map[string]string{"huge.zip": ReasonTooLarge, "big.bin": ReasonTooLarge, "p.png": ReasonNoPermission, "gone.txt": ReasonUnavailable}
	if len(st.Refused) != len(wantRefused) {
		t.Fatalf("refused %+v", st.Refused)
	}
	for _, r := range st.Refused {
		if wantRefused[r.Name] != r.Reason {
			t.Errorf("refusal %+v", r)
		}
	}

	rec, err := e.svc.Receive(e.ctx, ReceiveJob{Channel: "lark", TaskID: testTask, Number: testNumber, RoundID: testRound,
		Inbox: e.inbox, Manifest: st.Manifest})
	if err != nil {
		t.Fatal(err)
	}
	want := []File{
		{Path: filepath.Join(e.inbox, "9-1-截图_1.png"), Kind: "image", Name: "截图 1.png"},
		{Path: filepath.Join(e.inbox, "9-2-.._纪要.txt"), Kind: "file", Name: "../纪要.txt"},
	}
	if len(rec.Files) != 2 || rec.Files[0] != want[0] || rec.Files[1] != want[1] {
		t.Fatalf("received %+v", rec.Files)
	}
	if b, _ := os.ReadFile(want[1].Path); string(b) != "会议纪要\n" {
		t.Errorf("saved content %q", b)
	}
	if len(rec.Refused) != 4 {
		t.Errorf("refused %+v", rec.Refused)
	}
	if _, err := os.Stat(staging); !os.IsNotExist(err) {
		t.Errorf("staging directory left: %v", err)
	}
	rows := e.rows()
	wantRows := []string{"in/image/saved//9-1-截图_1.png", "in/file/saved//9-2-.._纪要.txt", "in/file/refused/too_large/",
		"in/file/refused/too_large/", "in/image/refused/no_permission/", "in/file/refused/unavailable/"}
	if strings.Join(rows, "\n") != strings.Join(wantRows, "\n") {
		t.Errorf("rows\n%s", strings.Join(rows, "\n"))
	}
	audit := e.audits()
	if len(audit) != 6 || audit[0] != "file_received/image size=17/saved/" || audit[2] != "file_received/file size=31457281/refused/too_large" {
		t.Errorf("audit %q", audit)
	}
	for _, n := range []string{"截图", "纪要", "huge", "big", "gone", ".png", ".txt"} {
		if strings.Contains(e.allAudit(), n) {
			t.Errorf("audit has the name part %q", n)
		}
	}

	// A replay or a fresh session gets the same files back; nothing moves
	// or is recorded twice.
	again, err := e.svc.Receive(e.ctx, ReceiveJob{Channel: "lark", TaskID: testTask, Number: testNumber, RoundID: testRound,
		Inbox: e.inbox, Manifest: st.Manifest})
	if err != nil || len(again.Files) != 2 || again.Files[0] != want[0] || len(again.Refused) != 4 {
		t.Fatalf("second receive %+v %v", again, err)
	}
	if n := len(e.rows()); n != 6 {
		t.Errorf("%d rows after the second receive", n)
	}
}

// A restart after the move and before the records: the staged file is gone
// but the inbox has its content, so the second Receive records it.
func TestReceiveAfterMoveWithoutRecord(t *testing.T) {
	e := newTenv(t)
	e.files.content["k"] = []byte("x")
	st := e.svc.Stage(e.ctx, StageJob{Channel: "lark", MessageID: "om", Refs: []im.Attachment{{Kind: "file", Name: "a.txt", ResourceKey: "k"}}})
	m, _ := decode(st.Manifest)
	if err := os.Rename(filepath.Join(e.svc.stagingPath(m.Staging), "1"), filepath.Join(e.inbox, "9-1-a.txt")); err != nil {
		t.Fatal(err)
	}
	rec, err := e.svc.Receive(e.ctx, ReceiveJob{TaskID: testTask, Number: testNumber, RoundID: testRound, Inbox: e.inbox, Manifest: st.Manifest})
	if err != nil || len(rec.Files) != 1 || rec.Files[0].Path != filepath.Join(e.inbox, "9-1-a.txt") {
		t.Fatalf("receive %+v %v", rec, err)
	}
	// A staged file that is simply gone is recorded as lost.
	st = e.svc.Stage(e.ctx, StageJob{Channel: "lark", MessageID: "om2", Refs: []im.Attachment{{Kind: "file", Name: "b.txt", ResourceKey: "k"}}})
	m, _ = decode(st.Manifest)
	os.RemoveAll(e.svc.stagingPath(m.Staging))
	e.db.Exec(`INSERT INTO round (id, task_id, kind, prompt, state, created_at) VALUES (10, 1, 'follow_up', 'p', 'queued', 0)`)
	rec, err = e.svc.Receive(e.ctx, ReceiveJob{TaskID: testTask, Number: testNumber, RoundID: 10, Inbox: e.inbox, Manifest: st.Manifest})
	if err != nil || len(rec.Files) != 0 || len(rec.Refused) != 1 || rec.Refused[0].Reason != ReasonLost {
		t.Fatalf("lost staging: %+v %v", rec, err)
	}
}

// A channel without file support refuses everything without a staging
// directory; Discard removes a staging directory; CleanupStaging removes
// only staging directories older than StagingRetention.
func TestDiscardAndCleanupStaging(t *testing.T) {
	e := newTenv(t)
	st := e.svc.Stage(e.ctx, StageJob{Channel: "dingtalk", Refs: []im.Attachment{{Kind: "image", Name: "a.png", ResourceKey: "x"}}})
	if len(st.Refused) != 1 || st.Refused[0].Reason != ReasonUnavailable {
		t.Fatalf("dingtalk without Files: %+v", st)
	}
	if m, _ := decode(st.Manifest); m.Staging != "" {
		t.Errorf("staging made for nothing: %q", m.Staging)
	}
	e.files.content["k"] = []byte("x")
	old := e.svc.Stage(e.ctx, StageJob{Channel: "lark", Refs: []im.Attachment{{Kind: "file", Name: "a", ResourceKey: "k"}}})
	keep := e.svc.Stage(e.ctx, StageJob{Channel: "lark", Refs: []im.Attachment{{Kind: "file", Name: "b", ResourceKey: "k"}}})
	gone := e.svc.Stage(e.ctx, StageJob{Channel: "lark", Refs: []im.Attachment{{Kind: "file", Name: "c", ResourceKey: "k"}}})
	dir := func(s Staged) string { m, _ := decode(s.Manifest); return e.svc.stagingPath(m.Staging) }
	e.svc.Discard(gone.Manifest)
	if _, err := os.Stat(dir(gone)); !os.IsNotExist(err) {
		t.Errorf("discarded staging still there: %v", err)
	}
	other := filepath.Join(e.app, "incoming", "not-a-staging-dir")
	os.MkdirAll(other, 0o700)
	now := time.Now()
	past := now.Add(-StagingRetention - time.Hour)
	for _, p := range []string{dir(old), other} {
		if err := os.Chtimes(p, past, past); err != nil {
			t.Fatal(err)
		}
	}
	n, err := e.svc.CleanupStaging(now)
	if err != nil || n != 1 {
		t.Fatalf("cleanup removed %d, %v", n, err)
	}
	for p, want := range map[string]bool{dir(old): false, dir(keep): true, other: true} {
		if _, err := os.Stat(p); (err == nil) != want {
			t.Errorf("%s exists=%v, want %v", filepath.Base(p), err == nil, want)
		}
	}
	e.svc.Discard(`{"staging":"../../app"}`)
	if _, err := os.Stat(e.app); err != nil {
		t.Errorf("Discard followed a forged staging name: %v", err)
	}
}
