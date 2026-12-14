package idesessions

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

func TestKiroStoreReadsLayout(t *testing.T) {
	root := t.TempDir()
	k := KiroStore{Root: root}
	if all, err := k.All(); err != nil || len(all) != 0 {
		t.Fatalf("empty store: %v %v", all, err)
	}
	base := time.Date(2026, 12, 7, 9, 0, 0, 0, time.UTC)
	mk := func(hash, id, meta string, msgAt time.Time, withMessages bool) string {
		dir := filepath.Join(root, hash, id)
		write(t, filepath.Join(dir, sessionFile), meta)
		os.Chtimes(filepath.Join(dir, sessionFile), base, base)
		if withMessages {
			write(t, filepath.Join(dir, messagesFile), say("assistant", "hi")+"\n")
			os.Chtimes(filepath.Join(dir, messagesFile), msgAt, msgAt)
		}
		return dir
	}
	mk("aaaa", "sess_1", `{"title":"一","workspacePaths":["/w/one","relative"]}`, base.Add(time.Hour), true)
	mk("bbbb", "sess_2", `{"title":"二","workspacePaths":["/w/two/"]}`, base, false)
	mk("cccc", "sess_1", `{"title":"一（旧）","workspacePaths":["/w/one"]}`, base.Add(-time.Hour), true)
	mk("eeee", "sess_bad", `not json`, base, true)
	write(t, filepath.Join(root, "ffff", "sess_3", "session.json", "x"), "a directory named session.json")
	if err := os.Symlink(filepath.Join(root, "aaaa", "sess_1"), filepath.Join(root, "bbbb", "sess_link")); err != nil {
		t.Fatal(err)
	}

	all, err := k.All()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, s := range all {
		got = append(got, filepath.Base(filepath.Dir(s.Dir))+"/"+s.ID+" "+s.Title+" "+strings.Join(s.WorkspacePaths, ","))
	}
	want := []string{"aaaa/sess_1 一 /w/one", "bbbb/sess_2 二 /w/two", "cccc/sess_1 一（旧） /w/one"}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("All:\n%v\nwant\n%v", got, want)
	}
	s, err := k.Find("sess_1")
	if err != nil || s.Title != "一" || !s.Updated.Equal(base.Add(time.Hour)) {
		t.Fatalf("Find: %+v %v", s, err)
	}
	for _, id := range []string{"sess_none", "../aaaa/sess_1", "sess_link", ""} {
		if _, err := k.Find(id); err != ErrNoSession {
			t.Fatalf("Find(%q): %v", id, err)
		}
	}
	if !k.Has("sess_2") || k.Has("sess_none") {
		t.Fatal("Has")
	}
}

func TestLastReplyAndTurns(t *testing.T) {
	dir := t.TempDir()
	s := KiroSession{ID: "sess_x", Dir: dir}
	lines := []string{
		say("assistant", "开场白"),
		say("user", "问一"),
		toolUse("fs_read a"),
		toolResult("工具输出"),
		say("assistant", "答一（上）"),
		say("assistant", "答一（下）"),
		`{"payload":{"type":"user","content":[{"type":"text","text":"问二"},{"type":"image","url":"x"}]}}`,
		`{"payload":{"type":"assistant","operationType":"Say","content":[{"text":"答二"}]}}`,
		`garbage`,
		say("user", "问三"),
	}
	write(t, filepath.Join(dir, messagesFile), strings.Join(lines, "\n")+"\n")
	reply, err := s.LastReply()
	if err != nil || reply != "答二" {
		t.Fatalf("LastReply %q %v", reply, err)
	}
	turns, err := s.LastTurns(3)
	if err != nil {
		t.Fatal(err)
	}
	want := []Turn{{User: "问一", Assistant: "答一（上）\n\n答一（下）", Last: "答一（下）"}, {User: "问二", Assistant: "答二", Last: "答二"}, {User: "问三"}}
	if !reflect.DeepEqual(turns, want) {
		t.Fatalf("LastTurns %+v", turns)
	}
	all, _ := s.LastTurns(10)
	if len(all) != 4 || all[0] != (Turn{Assistant: "开场白", Last: "开场白"}) {
		t.Fatalf("all turns %+v", all)
	}
}

// Only the end of a long messages.jsonl is read, and a line cut by the
// start of that window is not taken.
func TestTailWindow(t *testing.T) {
	dir := t.TempDir()
	s := KiroSession{ID: "sess_x", Dir: dir}
	head := say("assistant", "很早的回复")
	// One huge assistant line that straddles the window start.
	big := say("assistant", strings.Repeat("长", tailBytes/3+10))
	tail := say("assistant", "最后的回复")
	write(t, filepath.Join(dir, messagesFile), head+"\n"+big+"\n"+tail+"\n")
	entries, err := s.tail()
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 || entries[0].text != "最后的回复" {
		t.Fatalf("tail entries: %d", len(entries))
	}
}

func TestCopyTreeSkipsLinks(t *testing.T) {
	src := filepath.Join(t.TempDir(), "s")
	write(t, filepath.Join(src, sessionFile), "{}")
	write(t, filepath.Join(src, "sub", "x"), "x")
	secret := filepath.Join(t.TempDir(), "secret")
	write(t, secret, "SECRET")
	if err := os.Symlink(secret, filepath.Join(src, "link")); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(t.TempDir(), "d")
	if err := copyTree(src, dst); err != nil {
		t.Fatal(err)
	}
	snap := snapshot(t, dst)
	if _, ok := snap["link"]; ok || len(snap) != 4 {
		t.Fatalf("copy %v", snap)
	}
	if fi, _ := os.Stat(filepath.Join(dst, sessionFile)); fi.Mode().Perm() != 0o600 {
		t.Fatalf("mode %v", fi.Mode())
	}
}

func TestHashDir(t *testing.T) {
	// printf %s /tmp/x | shasum -a 256 | cut -c1-16
	if got := HashDir("/tmp/x"); got != "2e56aa36f538b33b" {
		t.Fatalf("HashDir %q", got)
	}
}
