package scheduler

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"agentrelay/internal/task"
)

// A message from the console's 对话 runs like a phone message: a new task
// in the workspace picked there, its card in the chat, the owner's words
// and the answer stored for the console. The chat's current task does not
// change, and a phone message still goes on with it.
func TestSendConsole(t *testing.T) {
	f := newFixture(t, "lark", task.Kiro)
	f.send(f.text(chatA, "fix login page"))
	f.started(task.Kiro)
	phone := f.taskOf(f.lastRound(chatA))
	f.waitRound(f.lastRound(chatA), task.RoundDone)

	sent, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "k1", WorkspaceID: 2, Text: "整理一下周报草稿"})
	if err != nil {
		t.Fatal(err)
	}
	l := f.started(task.Kiro)
	checkf(t, sent.TaskID != phone.ID && l.req.Prompt == "整理一下周报草稿" && l.req.Workspace == f.plain, "console task %+v request %+v", sent, l.req)
	var round int64
	if err := f.db.QueryRow(`SELECT MAX(id) FROM round WHERE task_id = ?`, sent.TaskID).Scan(&round); err != nil {
		t.Fatal(err)
	}
	f.waitRound(round, task.RoundDone)
	cards := f.rec.taskCards(round)
	checkf(t, len(cards) > 0 && cards[0].ReplyTo == "" && cards[0].Chat.ChatID == "chat-a", "the console task's card %+v", cards)
	c, err := f.store.Chat(f.ctx, 1)
	checkf(t, err == nil && c.CurrentTaskID == phone.ID, "current task %+v %v", c, err)

	// The answer is saved after the round is done (with the result card):
	// wait for it rather than read it the moment the round ends.
	var ms []task.ConvMessage
	var live *task.ConvRound
	f.eventually("the console answer", func() bool {
		ms, live, err = f.store.ConvMessages(f.ctx, sent.TaskID)
		return err == nil && len(ms) == 2
	})
	checkf(t, live == nil && len(ms) == 2 && ms[0].Role == "owner" && ms[0].Source == task.ConvConsole && ms[0].Text == "整理一下周报草稿" &&
		ms[1].Role == "ai" && ms[1].State == task.RoundDone && ms[1].Text == "做完了", "messages %+v", ms)
	var ev answerEvidence
	checkf(t, json.Unmarshal([]byte(ms[1].Evidence), &ev) == nil, "evidence %q", ms[1].Evidence)

	// The same message again (a retry) is the same task, not another.
	again, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "k1", WorkspaceID: 2, Text: "整理一下周报草稿"})
	checkf(t, err == nil && again.Duplicate && again.TaskID == sent.TaskID, "retry %+v %v", again, err)

	// A follow-up from the console continues that task; the phone's
	// current task still is the first.
	if _, err := f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "k2", TaskID: sent.TaskID, Text: "再加一节总结"}); err != nil {
		t.Fatal(err)
	}
	l = f.started(task.Kiro)
	checkf(t, l.req.Prompt == "再加一节总结" && l.req.SessionID != "", "follow-up %+v", l.req)
	c, _ = f.store.Chat(f.ctx, 1)
	checkf(t, c.CurrentTaskID == phone.ID, "current task after a console follow-up: %d", c.CurrentTaskID)
	f.idle()

	// The phone's own messages are stored too.
	ms, _, _ = f.store.ConvMessages(f.ctx, phone.ID)
	checkf(t, len(ms) == 2 && ms[0].Source == task.ConvPhone && ms[0].Text == "fix login page", "phone messages %+v", ms)

	// Refusals come back in words.
	_, err = f.s.SendConsole(f.ctx, 1, ConsoleMessage{Key: "k3", Text: "  "})
	var r ConsoleRefused
	checkf(t, errors.As(err, &r) && strings.Contains(string(r), "先写一句"), "empty message: %v", err)
}

// RoundSteps: what a running round's card shows (最近步骤); nothing for a
// round this process does not run.
func TestRoundSteps(t *testing.T) {
	s := &Scheduler{rounds: map[int64]*roundMem{}}
	if st, n := s.RoundSteps(9); st != nil || n != 0 {
		t.Fatalf("unknown round %v %d", st, n)
	}
	s.editRound(9, func(m *roundMem) { m.steps, m.stepsN = []string{"读代码", "跑测试"}, 5 })
	st, n := s.RoundSteps(9)
	if strings.Join(st, "|") != "读代码|跑测试" || n != 5 {
		t.Fatalf("steps %v %d", st, n)
	}
	st[0] = "x"
	if again, _ := s.RoundSteps(9); again[0] != "读代码" {
		t.Fatal("not a copy")
	}
}

// stepLine: a step as 证据 keeps it, one screened line of at most 120 runes.
func TestStepLine(t *testing.T) {
	long := strings.Repeat("长", 130)
	cases := []struct{ in, want string }{
		{"  读代码  ", "读代码"},
		{"跑测试\n第二行不要", "跑测试"},
		{long, strings.Repeat("长", 120) + "…"},
		{"\n", ""},
	}
	for _, c := range cases {
		if got := stepLine(c.in); got != c.want {
			t.Errorf("stepLine(%q) = %q, want %q", c.in, got, c.want)
		}
	}
	if got := stepLine("git push https://gho_SyntheticToken0123456789abcdef@github.com/x/y"); strings.Contains(got, "gho_Synthetic") {
		t.Errorf("a secret was kept: %q", got)
	}
}
