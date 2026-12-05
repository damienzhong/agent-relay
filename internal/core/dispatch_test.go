package core

import (
	"context"
	"testing"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/im"
	"agentrelay/internal/im/imtest"
)

type fixture struct {
	d     *Dispatcher
	errc  chan error
	chans map[im.ID]*imtest.Channel
	execs map[executor.ID]*executortest.Executor
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	f := &fixture{chans: map[im.ID]*imtest.Channel{}, execs: map[executor.ID]*executortest.Executor{}}
	chReg, exReg := im.NewRegistry(), executor.NewRegistry()
	for _, id := range []im.ID{"lark", "dingtalk"} {
		c := imtest.New(id)
		if err := chReg.Register(c); err != nil {
			t.Fatal(err)
		}
		f.chans[id] = c
	}
	for _, id := range []executor.ID{"kiro", "codex"} {
		e := executortest.New(id)
		if err := exReg.Register(e); err != nil {
			t.Fatal(err)
		}
		f.execs[id] = e
	}
	f.d = NewDispatcher(chReg, exReg, "/view")
	f.errc = make(chan error, 1)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	for _, c := range f.chans {
		go c.Receive(ctx, func(m im.DirectMessage) { f.errc <- f.d.Handle(ctx, m.MessageID, m) })
	}
	return f
}

// deliver sends text through the channel's Receive loop and waits for Handle.
func (f *fixture) deliver(t *testing.T, ch im.ID, taskID, text string) {
	t.Helper()
	msg := im.DirectMessage{MessageID: taskID, ChatID: "chat-" + string(ch), Text: text}
	if err := f.chans[ch].Deliver(context.Background(), msg); err != nil {
		t.Fatal(err)
	}
	if err := <-f.errc; err != nil {
		t.Fatalf("handle: %v", err)
	}
}

func TestEveryChannelReachesEveryExecutor(t *testing.T) {
	for _, ch := range []im.ID{"lark", "dingtalk"} {
		for _, ex := range []executor.ID{"kiro", "codex"} {
			t.Run(string(ch)+"->"+string(ex), func(t *testing.T) {
				f := newFixture(t)
				if err := f.d.SetRoute(ch, ex); err != nil {
					t.Fatal(err)
				}
				f.deliver(t, ch, "t1", "read README")

				for id, e := range f.execs {
					n := len(e.Requests())
					if id == ex && n != 1 || id != ex && n != 0 {
						t.Errorf("executor %s got %d calls", id, n)
					}
				}
				got := f.execs[ex].Requests()[0]
				if got.Prompt != "read README" || got.Workdir != "/view" || got.TaskID != "t1" {
					t.Errorf("request = %+v", got)
				}
				for id, c := range f.chans {
					sent, updates := c.Snapshot()
					if id != ch {
						if len(sent)+len(updates) != 0 {
							t.Errorf("channel %s touched", id)
						}
						continue
					}
					if len(sent) != 1 || sent[0].Card.State != im.CardQueued || sent[0].Ref.Channel != ch {
						t.Fatalf("sent = %+v", sent)
					}
					last := updates[len(updates)-1]
					if last.Ref != sent[0].Ref || last.Card.State != im.CardSucceeded || last.Card.Summary != string(ex)+": read README" {
						t.Errorf("final update = %+v", last)
					}
				}
			})
		}
	}
}

func TestSwitchExecutorAndShareExecutor(t *testing.T) {
	f := newFixture(t)
	steps := []struct {
		ch   im.ID
		ex   executor.ID
		task string
	}{
		{"lark", "kiro", "t1"},
		{"lark", "codex", "t2"},     // same channel switched to another executor
		{"dingtalk", "codex", "t3"}, // two channels share one executor
	}
	for _, s := range steps {
		if err := f.d.SetRoute(s.ch, s.ex); err != nil {
			t.Fatal(err)
		}
		f.deliver(t, s.ch, s.task, s.task)
	}
	want := map[executor.ID][]string{"kiro": {"t1"}, "codex": {"t2", "t3"}}
	for id, tasks := range want {
		got := f.execs[id].Requests()
		if len(got) != len(tasks) {
			t.Fatalf("%s calls = %d, want %d", id, len(got), len(tasks))
		}
		for i, task := range tasks {
			if got[i].TaskID != task {
				t.Errorf("%s call %d = %s, want %s", id, i, got[i].TaskID, task)
			}
		}
	}
}

func TestSetRouteRejectsUnknown(t *testing.T) {
	f := newFixture(t)
	if err := f.d.SetRoute("feishu", "kiro"); err == nil {
		t.Error("unknown channel accepted")
	}
	if err := f.d.SetRoute("lark", "claude"); err == nil {
		t.Error("unknown executor accepted")
	}
	if err := f.d.Handle(context.Background(), "t1", im.DirectMessage{Channel: "lark"}); err == nil {
		t.Error("unrouted channel handled")
	}
}
