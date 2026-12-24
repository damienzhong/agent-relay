package idesessions

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

const sessA = "sess_00000000-0000-4000-8000-00000000000a"

// The guard test of design「数据模型」session_import: /use of a synthetic
// session, then two rounds; the original session directory does not
// change by a single byte (nor its times), and the rounds resume the copy
// that sits under the hash of the task's copy in AgentRelay's KIRO_HOME.
func TestUseThenTwoRoundsLeavesOriginalUntouched(t *testing.T) {
	f := newFixture(t, task.Kiro)
	orig := f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now().Add(-time.Hour),
		say("user", "把登录页的按钮改成蓝色"), toolUse("fs_read login.html"), toolResult("<html>…"), say("assistant", "改好了"))
	before := snapshot(t, orig)

	f.send("/list")
	if got := f.lastReply(); !strings.Contains(got, "1. notes · 修登录页 · 今天 14:00") {
		t.Fatalf("/list reply:\n%s", got)
	}
	f.send("/use 1")
	if got := f.lastReply(); got != "已接手「修登录页」，#1。\n最近一个任务：把登录页的按钮改成蓝色\n最后的回复：改好了\n发消息接着做。" {
		t.Fatalf("/use reply %q", got)
	}
	tk, err := f.store.Task(f.ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if tk.Source != sourceSessionImport || tk.SessionID != sessA || tk.WorkspaceID != 1 || tk.LatestRoundID != 0 {
		t.Fatalf("task %+v", tk)
	}
	if got := f.str(`SELECT method || ' ' || copied_session_id || ' ' || source_session_id FROM session_import WHERE task_id=1`); got != "resume "+sessA+" "+sessA {
		t.Fatalf("session_import %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM audit_event WHERE event_type='session_imported' AND task_number=1 AND target='resume'`); n != 1 {
		t.Fatalf("session_imported audit rows: %d", n)
	}
	copied := filepath.Join(f.app, "kiro-home", "sessions", HashDir(f.notes), sessA)
	if snap := snapshot(t, copied); snap[messagesFile] == "" || snap[sessionFile] == "" {
		t.Fatalf("copy at %s: %v", copied, snap)
	}

	f.send("接着做：再加一个忘记密码的链接")
	first := f.lastRound()
	f.waitDone(first)
	f.send("再把字号调大一点")
	second := f.lastRound()
	f.waitDone(second)

	reqs := f.kiro.requests()
	if len(reqs) != 2 {
		t.Fatalf("%d runs", len(reqs))
	}
	if reqs[0].SessionID != sessA || reqs[1].SessionID != sessA || reqs[0].Workspace != f.notes {
		t.Fatalf("runs: %+v / %+v", reqs[0], reqs[1])
	}
	want := "接着做：再加一个忘记密码的链接"
	if reqs[0].Prompt != want {
		t.Fatalf("first prompt %q", reqs[0].Prompt)
	}
	if reqs[1].Prompt != "再把字号调大一点" {
		t.Fatalf("second prompt %q", reqs[1].Prompt)
	}
	if len(f.kiro.missing) != 0 {
		t.Fatalf("runs did not find their session copy: %v", f.kiro.missing)
	}
	data, err := os.ReadFile(filepath.Join(copied, messagesFile))
	if err != nil || !strings.Contains(string(data), "手机上第 1 轮") || !strings.Contains(string(data), "手机上第 2 轮") {
		t.Fatalf("the copy did not get the rounds: %q %v", data, err)
	}
	if after := snapshot(t, orig); !reflect.DeepEqual(before, after) {
		t.Fatalf("original session changed:\nbefore %v\nafter  %v", before, after)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.app, "ide-import", "staging")); len(entries) != 0 {
		t.Fatalf("staging left: %v", entries)
	}
}

// The other guard test: a session whose folder is not an added workspace
// makes no task, copies nothing and asks for the folder first; the same
// event again gets no second reply.
func TestUseOutsideAddedWorkspacesMakesNoTask(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "别处的会话", []string{f.other}, f.clock.Now().Add(-time.Minute), say("assistant", "好"))
	f.session("sess_00000000-0000-4000-8000-00000000000b", "草稿里的", []string{f.draft}, f.clock.Now().Add(-2*time.Minute),
		say("assistant", "好"))
	f.send("/list")
	if got := f.lastReply(); strings.Contains(got, "别处的会话") || !strings.Contains(got, "1. draft · 草稿里的") {
		t.Fatalf("/list reply:\n%s", got)
	}
	// The list said draft; the workspace is removed before /use.
	if err := f.store.RemoveWorkspace(f.ctx, 2); err != nil {
		t.Fatal(err)
	}
	ev := f.send("/use 1")
	if got := f.lastReply(); got != "先在引导页添加 draft，再接手这个会话。" {
		t.Fatalf("/use reply %q", got)
	}
	n := len(f.rec.replies())
	f.handle(ev) // redelivered
	if len(f.rec.replies()) != n {
		t.Fatal("a redelivered /use was answered again")
	}
	// A cache entry of a session that never was in an added folder.
	f.sql(`UPDATE chat_state SET list_cache=? WHERE binding_id=1`, `{"executor":"kiro","items":[{"n":1,"id":"`+sessA+`","title":"别处的会话"}]}`)
	f.send("/use 1")
	if got := f.lastReply(); got != "先在引导页添加 elsewhere，再接手这个会话。" {
		t.Fatalf("/use reply %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM task`) + f.count(`SELECT COUNT(*) FROM session_import`); n != 0 {
		t.Fatalf("%d tasks or imports", n)
	}
	if _, err := os.Stat(filepath.Join(f.app, "kiro-home", "sessions")); !os.IsNotExist(err) {
		t.Fatalf("something was copied into KIRO_HOME: %v", err)
	}
}

func TestUseRepliesWithoutList(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.send("/use 1")
	if got := f.lastReply(); got != textNoList {
		t.Fatalf("reply %q", got)
	}
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("assistant", "好"))
	f.send("/list")
	f.send("/use 3")
	if got := f.lastReply(); got != "上次的列表里没有第 3 个会话，先发 /list 看一下。" {
		t.Fatalf("reply %q", got)
	}
	// The line moved to Codex after the list.
	f.sql(`UPDATE executor_profile SET executor='codex'`)
	f.send("/use 1")
	if got := f.lastReply(); got != textRelist {
		t.Fatalf("reply %q", got)
	}
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 0 {
		t.Fatalf("%d tasks", n)
	}
}

// R9.2 with R10.1: while intake is paused /use answers the R10.1 line and
// makes no task, not even after /resume when the event comes again.
func TestUseWhileIntakePaused(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(), say("assistant", "好"))
	f.send("/list")
	f.send("/pause")
	ev := f.send("/use 1")
	if got := f.lastReply(); got != "已暂停接单，发 /resume 恢复" {
		t.Fatalf("reply %q", got)
	}
	f.send("/resume")
	f.handle(ev)
	if n := f.count(`SELECT COUNT(*) FROM task`); n != 0 {
		t.Fatalf("%d tasks", n)
	}
	if got := f.str(`SELECT result FROM inbound_event WHERE dedup_key=?`, ev.DedupKey); got != task.ResultRefused {
		t.Fatalf("inbound_event result %q", got)
	}
	if entries, _ := os.ReadDir(filepath.Join(f.app, "ide-import", "staging")); len(entries) != 0 {
		t.Fatalf("staging left: %v", entries)
	}
}

// A second import of a session whose copy is already in KIRO_HOME starts a
// new session: the first round gets the original's last three exchanges
// (text only, no tool calls or output) and the card says so.
func TestSecondImportStartsOverWithLastTurns(t *testing.T) {
	f := newFixture(t, task.Kiro)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now(),
		say("user", "第一问"), say("assistant", "第一答"),
		say("user", "第二问"), toolUse("execute_bash ls"), toolResult("SECRET-TOOL-OUTPUT"), say("assistant", "第二答"),
		say("user", "第三问"), say("assistant", "第三答"),
		say("user", "第四问"), say("assistant", "第四答"))
	f.send("/list")
	f.send("/use 1")
	f.send("/use 1")
	if got := f.lastReply(); got != "已接手「修登录页」，#2。\n最近一个任务：第四问\n最后的回复：第四答\n发消息接着做。" {
		t.Fatalf("second /use reply %q", got)
	}
	if got := f.str(`SELECT method || ' ' || COALESCE(copied_session_id, '-') FROM session_import WHERE task_id=2`); got != "summary -" {
		t.Fatalf("second import %q", got)
	}
	f.send("接着做")
	r := f.lastRound()
	f.waitDone(r)
	reqs := f.kiro.requests()
	if len(reqs) != 1 || reqs[0].SessionID != "" {
		t.Fatalf("runs %+v", reqs)
	}
	p := reqs[0].Prompt
	for _, want := range []string{"原会话没法直接续上", "【用户】第二问\n【助手】第二答", "【用户】第三问\n【助手】第三答", "【用户】第四问\n【助手】第四答"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, p)
		}
	}
	for _, not := range []string{"第一问", "SECRET-TOOL-OUTPUT", "execute_bash"} {
		if strings.Contains(p, not) {
			t.Fatalf("prompt has %q:\n%s", not, p)
		}
	}
	if !strings.HasSuffix(p, "\n\n接着做") {
		t.Fatalf("prompt does not end with the message:\n%s", p)
	}
	cards := f.rec.cards(r)
	if len(cards) == 0 || !contains(cards[len(cards)-1].Notes, scheduler.NoteSessionSummary) {
		t.Fatalf("card notes: %+v", cards)
	}
}

// The last turns are bounded: each text at maxSummaryPart runes, all of
// them at about maxSummary, the oldest dropped first.
func TestSummaryTextLimits(t *testing.T) {
	long := strings.Repeat("长", maxSummaryPart+500)
	turns := []Turn{{User: "最早的问题", Assistant: long}, {User: long, Assistant: long}, {User: "最后的问题", Assistant: "最后的回答"}}
	got := summaryText(turns)
	if strings.Contains(got, "最早的问题") || !strings.Contains(got, "【用户】最后的问题\n【助手】最后的回答") {
		t.Fatalf("summary keeps the wrong turns:\n%.200s", got)
	}
	if strings.Contains(got, strings.Repeat("长", maxSummaryPart+1)) || !strings.Contains(got, strings.Repeat("长", maxSummaryPart)+"…") {
		t.Fatal("a text is not clipped at maxSummaryPart")
	}
	if n := utf8.RuneCountInString(got); n > maxSummary+200 {
		t.Fatalf("summary has %d runes", n)
	}
}

func contains(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// Codex: /list asks thread/list for the added workspaces' paths and shows
// the name or the preview; /use forks the thread (never resumes the
// owner's), the first round resumes the fork, a fork without a task is
// deleted, and the copy cleanup deletes the task's fork.
func TestCodexListUseAndForkCleanup(t *testing.T) {
	f := newFixture(t, task.Codex)
	now := f.clock.Now()
	f.codex.threads = []Thread{
		{ID: "thread-old", Name: "", Preview: "整理一下草稿目录里的文件，然后写个总结", Cwd: f.draft, Updated: now.Add(-48 * time.Hour)},
		{ID: "thread-new", Name: "重构登录", Preview: "ignored", Cwd: f.notes, Updated: now.Add(-time.Minute)},
		{ID: "thread-away", Name: "别处", Cwd: f.other, Updated: now},
	}
	f.send("/list")
	got := f.lastReply()
	if !strings.HasPrefix(got, "最近的 Codex 会话：\n1. notes · 重构登录 · 今天 14:59\n2. draft · 整理一下草稿目录里的文件，然后写个总结 · 12-05 15:00\n") || strings.Contains(got, "别处") {
		t.Fatalf("/list reply:\n%s", got)
	}
	if cwds := f.codex.listCwds[0]; !reflect.DeepEqual(cwds, []string{f.notes, f.draft}) {
		t.Fatalf("thread/list cwd %v", cwds)
	}

	ev := f.send("/use 1")
	if got := f.lastReply(); got != "已接手「重构登录」，#1。发消息接着做。" {
		t.Fatalf("/use reply %q", got)
	}
	f.handle(ev) // redelivered: the extra fork is deleted again
	if want := []string{"thread-new " + filepath.Join(f.app, "ide-import"), "thread-new " + filepath.Join(f.app, "ide-import")}; !reflect.DeepEqual(f.codex.forks, want) {
		t.Fatalf("forks %v", f.codex.forks)
	}
	if !reflect.DeepEqual(f.codex.deleted, []string{"fork-2"}) {
		t.Fatalf("deleted %v", f.codex.deleted)
	}
	tk, _ := f.store.Task(f.ctx, 1)
	if tk.SessionID != "fork-1" {
		t.Fatalf("task session %q", tk.SessionID)
	}
	f.send("接着重构")
	r := f.lastRound()
	f.waitDone(r)
	reqs := f.codexEx.requests()
	if len(reqs) != 1 || reqs[0].SessionID != "fork-1" || reqs[0].Prompt != "接着重构" {
		t.Fatalf("runs %+v", reqs)
	}

	if err := f.svc.TaskCleaned(f.ctx, tk.ID); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(f.codex.deleted, []string{"fork-2", "fork-1"}) {
		t.Fatalf("deleted %v", f.codex.deleted)
	}
	// The next daily cleanup finds nothing left of it.
	if err := f.svc.TaskCleaned(f.ctx, tk.ID); err != nil || len(f.codex.deleted) != 2 {
		t.Fatalf("second cleanup: %v %v", err, f.codex.deleted)
	}

	// A fork that fails: the task starts a new thread with the last turns.
	f.codex.forkErr = os.ErrPermission
	f.codex.turns["thread-old"] = []Turn{{User: "整理草稿", Assistant: "整理好了"}}
	f.send("/use 2")
	f.send("继续整理")
	r = f.lastRound()
	f.waitDone(r)
	reqs = f.codexEx.requests()
	last := reqs[len(reqs)-1]
	if last.SessionID != "" || !strings.Contains(last.Prompt, "【用户】整理草稿\n【助手】整理好了") {
		t.Fatalf("run after a failed fork: %+v", last)
	}
	if err := f.svc.TaskCleaned(f.ctx, 2); err != nil || len(f.codex.deleted) != 2 {
		t.Fatalf("cleanup of a task without a fork: %v %v", err, f.codex.deleted)
	}
}

// While intake is paused /use on Codex does not fork at all.
func TestCodexUseWhileIntakePausedForksNothing(t *testing.T) {
	f := newFixture(t, task.Codex)
	f.codex.threads = []Thread{{ID: "thread-new", Name: "重构登录", Cwd: f.notes, Updated: f.clock.Now()}}
	f.send("/list")
	f.send("/pause")
	f.send("/use 1")
	if got := f.lastReply(); got != textIntakePaused || len(f.codex.forks) != 0 {
		t.Fatalf("reply %q, forks %v", got, f.codex.forks)
	}
}

// With the owner's sessions shared (「和 IDE 一样」), /use continues the IDE
// session itself: nothing is copied, the task resumes the original's ID.
func TestUseSharedContinuesInPlace(t *testing.T) {
	f := newFixture(t, task.Kiro)
	s := f.settings.Load().(Settings)
	s.Shared = true
	f.settings.Store(s)
	f.session(sessA, "修登录页", []string{f.notes}, f.clock.Now().Add(-time.Hour), say("user", "改按钮"), say("assistant", "改好了"))
	f.send("/list")
	f.send("/use 1")
	tk, err := f.store.Task(f.ctx, 1)
	if err != nil || tk.SessionID != sessA {
		t.Fatalf("task %+v %v", tk, err)
	}
	if _, err := os.Stat(filepath.Join(f.app, "kiro-home", "sessions", HashDir(f.notes), sessA)); err == nil {
		t.Fatal("the session was copied")
	}
}
