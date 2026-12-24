package scheduler

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/task"
)

func reply(text string, pct float64, session string, credits float64) play {
	return func(l *live) executor.Result {
		l.cb.OnOutput()
		return executor.Result{Outcome: executor.Succeeded, Reply: text, ContextPct: pct, ContextKnown: true, SessionID: session, Credits: credits}
	}
}

// A Kiro follow-up whose session is past the threshold: the old session
// writes handoff notes in the run's first process, they are kept with the
// task's data, the round runs in a new session with them, and the run
// records the handoff, both processes' credits and the new session's
// context. /keep stays; the switch turns it off.
func TestSessionHandoff(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	off := false
	f.s.cfg.Options = func() Options { return Options{NoHandoff: off} }
	k := f.exec[task.Kiro]
	k.then(reply("第一轮做完了", 65, "", 0.5))
	f.send(f.text(chatA, "改一下登录页"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	t1 := f.taskOf(r1)
	// The answer is stored just after the round ends (the result card).
	for i := 0; i < 200 && f.count(`SELECT COUNT(*) FROM conv_message WHERE round_id=? AND role='ai'`, r1) == 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}

	k.then(reply("## 交接说明\n登录页改到一半", 66, "", 0.1), reply("第二轮做完了", 9, "kiro-session-new", 0.2))
	r2 := f.followUp(t1, "接着改按钮颜色", false)
	h := f.started(task.Kiro)
	n := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, h.req.SessionID == "kiro-session-1" && strings.Contains(h.req.Prompt, "会话交接") && strings.Contains(h.req.Prompt, "接着改按钮颜色"),
		"handoff request %+v", h.req)
	checkf(t, n.req.SessionID == "" && strings.Contains(n.req.Prompt, "登录页改到一半") && strings.HasSuffix(n.req.Prompt, "接着改按钮颜色"),
		"new session request %+v", n.req)
	// AgentRelay's own record follows the notes: the owner's words of the
	// earlier round and how it ended, not this round's message.
	facts := n.req.Prompt[strings.Index(n.req.Prompt, "登录页改到一半"):strings.Index(n.req.Prompt, "用户这一轮的消息")]
	checkf(t, strings.Contains(facts, "AgentRelay 记下的事实") && strings.Contains(facts, "「改一下登录页」") && strings.Contains(facts, "做完了") &&
		!strings.Contains(facts, "接着改按钮颜色"), "facts %q", facts)
	checkf(t, f.taskOf(r2).SessionID == "kiro-session-new", "session %q", f.taskOf(r2).SessionID)
	checkf(t, f.str(`SELECT handoff || ' ' || round(credits, 2) || ' ' || context_pct FROM run WHERE round_id=?`, r2) == "1 0.3 9.0",
		"run %s", f.str(`SELECT handoff || ' ' || round(credits, 2) || ' ' || context_pct FROM run WHERE round_id=?`, r2))
	files, _ := filepath.Glob(filepath.Join(f.app, "handoffs", "1", "*.md"))
	checkf(t, len(files) == 1, "notes files %v", files)
	if len(files) == 1 {
		b, _ := os.ReadFile(files[0])
		fi, _ := os.Stat(files[0])
		checkf(t, strings.Contains(string(b), "登录页改到一半") && strings.Contains(string(b), "「改一下登录页」") && fi.Mode().Perm() == 0o600, "notes %q %v", b, fi.Mode())
		checkf(t, strings.Contains(n.req.Prompt, files[0]), "the prompt names the notes file")
	}
	checkf(t, slices.Contains(f.endCard(r2).Notes, NoteHandoffDonePrefix+"65") && !slices.Contains(f.endCard(r2).Notes, NoteHandoffPrefix+"65"),
		"notes %v", f.endCard(r2).Notes)

	// Full again, but /keep: one process in the same session, the word taken off.
	k.then(reply("第三轮", 70, "", 0))
	r3 := f.followUp(t1, "第三轮", false)
	f.started(task.Kiro)
	f.waitRound(r3, task.RoundDone)
	k.then(reply("第四轮做完了", 72, "", 0))
	r4 := f.followUp(t1, "/keep 第四轮", false)
	l4 := f.started(task.Kiro)
	f.waitRound(r4, task.RoundDone)
	checkf(t, l4.req.SessionID == "kiro-session-new" && l4.req.Prompt == "第四轮", "/keep request %+v", l4.req)

	// Turned off.
	off = true
	r5 := f.followUp(t1, "第五轮", false)
	l5 := f.started(task.Kiro)
	f.waitRound(r5, task.RoundDone)
	checkf(t, l5.req.SessionID == "kiro-session-new" && l5.req.Prompt == "第五轮", "handoff off %+v", l5.req)
	checkf(t, f.count(`SELECT COUNT(*) FROM run WHERE handoff=1`) == 1, "handoffs")
}

// A failed handoff keeps the round in the old session, with the note.
func TestSessionHandoffFails(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	k := f.exec[task.Kiro]
	k.then(reply("第一轮", 80, "", 0))
	f.send(f.text(chatA, "改一下登录页"))
	f.started(task.Kiro)
	r1 := f.lastRound(chatA)
	f.waitRound(r1, task.RoundDone)
	k.then(func(l *live) executor.Result { return executor.Result{Outcome: executor.Failed, ErrorCode: "x"} }, reply("第二轮", 81, "", 0))
	r2 := f.followUp(f.taskOf(r1), "第二轮", false)
	f.started(task.Kiro)
	l := f.started(task.Kiro)
	f.waitRound(r2, task.RoundDone)
	checkf(t, l.req.SessionID == "kiro-session-1" && l.req.Prompt == "第二轮", "request %+v", l.req)
	checkf(t, slices.Contains(f.endCard(r2).Notes, NoteHandoffFailedPrefix+"80"), "notes %v", f.endCard(r2).Notes)
}

func TestParseDirectives(t *testing.T) {
	for _, c := range []struct {
		in, rest, tier string
		keep           bool
	}{
		{"改一下", "改一下", "", false},
		{"/keep 改一下", "改一下", "", true},
		{"/Opus /keep\n重新设计", "重新设计", "opus", true},
		{"/haiku。看日志", "/haiku。看日志", "", false},
		{"/sonnet", "", "sonnet", false},
		{"/keeper 改", "/keeper 改", "", false},
	} {
		d, rest := parseDirectives(c.in)
		if rest != c.rest || d.tier != c.tier || d.keep != c.keep {
			t.Errorf("%q: %+v %q", c.in, d, rest)
		}
	}
}

// roundFact: a round's end in words from its evidence; secrets are screened.
func TestRoundFact(t *testing.T) {
	ev := `{"branch":"fix/a","files_total":10,"files":[{"Path":"a.go","Change":"modified"},{"Path":"b.go","Change":"added"}],` +
		`"test":{"command":"go test ./... token=ghp_abcdefghijklmnopqrstuvwxyz0123456789","exit_code":1},` +
		`"proxies":[{"kind":"pr","branch":"fix/a","state":"succeeded","result":"https://github.com/x/y/pull/3"},{"kind":"push","branch":"fix/a","state":"unknown"}]}`
	got := roundFact(task.ConvMessage{State: task.RoundDone, Evidence: ev})
	want := "做完了 · 分支 fix/a · 改了 10 个文件：a.go、b.go 等 · 测试 go test ./... "
	checkf(t, strings.HasPrefix(got, want) && !strings.Contains(got, "ghp_") && strings.Contains(got, "没通过（退出码 1）") &&
		strings.Contains(got, "开 PR fix/a 成功 https://github.com/x/y/pull/3") && strings.HasSuffix(got, "推送 fix/a 结果不明"), "fact %q", got)
	checkf(t, roundFact(task.ConvMessage{State: task.RoundNotDone, Reason: task.ReasonCancelled}) == "用户中止了", "cancelled")
	checkf(t, roundFact(task.ConvMessage{State: task.RoundDone, Evidence: "not json"}) == "做完了", "bad evidence")
}
