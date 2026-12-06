package card

import (
	"bytes"
	"context"
	"encoding/json"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"time"

	"agentrelay/internal/card/dingtalk"
	"agentrelay/internal/card/lark"
	"agentrelay/internal/executor"
	"agentrelay/internal/im"
	"agentrelay/internal/putback"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

var update = flag.Bool("update", false, "rewrite the expected cards in testdata")

// snapCase draws one card through the Notifier and returns what was sent.
type snapCase struct {
	name string
	draw func(f *fixture, b int64) im.Card
}

func lastCard(f *fixture, b int64) im.Card {
	calls := f.outs[chatFor(b).Channel].ok()
	return calls[len(calls)-1].card
}

func doneCard(b, taskID, roundID, cardID int64) scheduler.TaskCard {
	return scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "**周报写好了：本周 3 件进展、2 个待办、1 个风险。**",
		PutBack: task.PutBackOffered, Files: []scheduler.FileChange{{Path: "周报/12月第1周.md", Change: "added"},
			{Path: "草稿/旧周报.md", Change: "deleted"}}, Elapsed: 2*time.Minute + 40*time.Second, Credits: 0.42}
}

var snapCases = []snapCase{
	{"task-queued", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 12, 1, "kiro")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardQueued, FollowUp: true})
		return lastCard(f, b)
	}},
	{"task-running", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 12, 1, "kiro")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardRunning, Steps: []string{"读了 3 份会议记录", "正在写周报"}, Stop: true,
			Elapsed: 70 * time.Second})
		return lastCard(f, b)
	}},
	{"task-waiting", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 15, 1, "codex")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 15, RoundID: roundID,
			Executor: task.Codex, Kind: task.KindPlain, State: scheduler.CardRunning, Steps: []string{"整理好了 4 张发票"},
			Waiting: "上传到网络服务（curl）", Stop: true, Elapsed: 2 * time.Minute})
		return lastCard(f, b)
	}},
	{"task-done-plain", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 12, 1, "kiro")
		f.notify(doneCard(b, taskID, roundID, cardID))
		return lastCard(f, b)
	}},
	{"task-put-back", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 12, 1, "kiro")
		f.notify(doneCard(b, taskID, roundID, cardID))
		f.clock.Advance(6 * time.Minute)
		f.notify(scheduler.TaskPutBack{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 12, State: task.RecordDone,
			TaskState: task.PutBackDone, At: f.clock.Now(), Written: []string{"周报/12月第1周.md", "草稿/旧周报.md"},
			Held: []putback.Held{{Path: "链接.md", Reason: putback.ReasonNotRegular}}})
		return lastCard(f, b)
	}},
	{"task-done-git", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 14, 2, "codex")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 14, RoundID: roundID,
			Executor: task.Codex, Kind: task.KindGit, State: scheduler.CardDone, Reply: "修好了回调重复入账，测试全部通过。",
			Files: []scheduler.FileChange{{Path: "payment/callback.go", Change: "modified"}, {Path: "payment/retry.go", Change: "modified"}},
			Git: &scheduler.GitStats{Branch: "ar/14/payment-dedup", Commits: 2, Insertions: 38, Deletions: 6,
				MergeCommand: "git merge ar/14/payment-dedup"},
			Test: &executor.TestResult{Command: "go test", ExitCode: 0},
			Proxies: []task.ProxyRecord{{Kind: "push", Remote: "origin", Branch: "ar/14/payment-dedup", State: task.ProxySucceeded},
				{Kind: "pr", Remote: "origin", Branch: "ar/14/payment-dedup", State: task.ProxySucceeded,
					Result: "https://github.com/example/shop/compare/main...ar/14/payment-dedup?expand=1"}},
			Elapsed: 6*time.Minute + 12*time.Second})
		return lastCard(f, b)
	}},
	{"task-not-done", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 18, 2, "kiro")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 18, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindGit, State: scheduler.CardNotDone, Reason: task.ReasonCancelled, Kept: true,
			Git: &scheduler.GitStats{Branch: "ar/18/contract-check"}, Files: []scheduler.FileChange{{Path: "合同.md", Change: "modified"}},
			Elapsed: 30 * time.Second, Credits: 0.1})
		return lastCard(f, b)
	}},
	{"task-needs-owner", func(f *fixture, b int64) im.Card {
		taskID, roundID, cardID := f.newTask(b, 19, 1, "kiro")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 19, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardNeedsOwner, Reason: task.PauseLoginExpired, Kept: true})
		return lastCard(f, b)
	}},
	{"approval-pending", func(f *fixture, b int64) im.Card {
		taskID, _, _ := f.newTask(b, 15, 2, "codex")
		id := f.card(b, task.CardApproval, taskID)
		f.notify(scheduler.ApprovalCard{Chat: chatFor(b), CardID: id, ApprovalID: 7, TaskID: taskID, Number: 15, State: "pending",
			Summary: "推送和 PR（git push）", RuleID: "ask.push",
			Push:      &scheduler.PushPlan{Remote: "origin", Branch: "ar/15/invoices", PR: true, Base: "main"},
			ExpiresAt: f.clock.Now().Add(30 * time.Minute)})
		return lastCard(f, b)
	}},
	{"approval-approved", func(f *fixture, b int64) im.Card {
		taskID, _, _ := f.newTask(b, 15, 1, "codex")
		id := f.card(b, task.CardApproval, taskID)
		in := scheduler.ApprovalCard{Chat: chatFor(b), CardID: id, ApprovalID: 7, TaskID: taskID, Number: 15, State: "pending",
			Summary: "上传到网络服务（curl）", RuleID: "ask.upload", ExpiresAt: f.clock.Now().Add(30 * time.Minute)}
		f.notify(in)
		f.clock.Advance(5 * time.Minute)
		in.State, in.Source, in.DecidedAt = task.Approved, task.SourceButton, f.clock.Now()
		f.notify(in)
		return lastCard(f, b)
	}},
	{"conflict-waiting", func(f *fixture, b int64) im.Card {
		taskID, _, _ := f.newTask(b, 14, 1, "kiro")
		id := f.card(b, task.CardConflict, taskID)
		f.notify(scheduler.ConflictCard{Chat: chatFor(b), CardID: id, PutBackID: 3, TaskID: taskID, Number: 14,
			Conflicts: []putback.Conflict{{Path: "报价汇总.xlsx", Change: "modified", Exists: true, ModTime: f.clock.Now().Add(-38 * time.Minute)},
				{Path: "旧报价.xlsx", Change: "modified"}}})
		return lastCard(f, b)
	}},
	{"conflict-chosen", func(f *fixture, b int64) im.Card {
		taskID, _, _ := f.newTask(b, 14, 1, "kiro")
		id := f.card(b, task.CardConflict, taskID)
		f.notify(scheduler.ConflictCard{Chat: chatFor(b), CardID: id, PutBackID: 3, TaskID: taskID, Number: 14,
			Conflicts: []putback.Conflict{{Path: "报价汇总.xlsx", Change: "modified", Exists: true, ModTime: f.clock.Now()}}})
		f.clock.Advance(2 * time.Minute)
		f.notify(scheduler.ConflictCard{Chat: chatFor(b), CardID: id, PutBackID: 3, TaskID: taskID, Number: 14, Choice: task.ChoiceMine})
		return lastCard(f, b)
	}},
	{"verify", func(f *fixture, b int64) im.Card {
		v := VerifyCard{Chat: chatFor(b), VerifyID: "v-1", State: VerifyReceived, At: f.clock.Now()}
		d, err := f.n.Verify(context.Background(), v)
		if err != nil {
			f.t.Fatal(err)
		}
		v.CardID, v.State = d.CardID, VerifyUpdated
		if _, err := f.n.Verify(context.Background(), v); err != nil {
			f.t.Fatal(err)
		}
		return lastCard(f, b)
	}},
	{"ide-notice", func(f *fixture, b int64) im.Card {
		if _, err := f.n.IDENotice(context.Background(), IDENotice{Chat: chatFor(b), Session: "s-1", Title: "重构支付回调",
			Conclusion: "改完了：\n- 去掉了重复入账\n- 补了 3 个测试"}); err != nil {
			f.t.Fatal(err)
		}
		f.settle()
		return lastCard(f, b)
	}},
}

// Snapshot tests: the cards as each platform gets them, against the
// expected JSON in testdata (go test -run TestSnapshots -update rewrites
// them).
func TestSnapshots(t *testing.T) {
	for _, c := range snapCases {
		for _, b := range []int64{1, 2} {
			f := newFixture(t)
			card := c.draw(f, b)
			var raw []byte
			var err error
			dir := "lark"
			if b == 1 {
				raw, err = lark.Card(card)
			} else {
				dir = "dingtalk"
				raw, err = dingtalk.CardData(card)
			}
			if err != nil {
				t.Fatal(err)
			}
			var pretty bytes.Buffer
			if err := json.Indent(&pretty, raw, "", "  "); err != nil {
				t.Fatal(err)
			}
			pretty.WriteByte('\n')
			path := filepath.Join("testdata", dir, c.name+".json")
			if *update {
				if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, pretty.Bytes(), 0o644); err != nil {
					t.Fatal(err)
				}
				continue
			}
			want, err := os.ReadFile(path)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(pretty.Bytes(), want) {
				t.Errorf("%s differs from %s:\n%s", c.name, path, pretty.String())
			}
		}
	}
}
