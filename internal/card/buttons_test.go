package card

import (
	"context"
	"encoding/json"
	"reflect"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/card/lark"
	"agentrelay/internal/im"
	"agentrelay/internal/putback"
	"agentrelay/internal/scheduler"
	"agentrelay/internal/task"
)

// larkValues are the callback values of a Lark card's buttons.
func larkValues(t *testing.T, c im.Card) []map[string]string {
	t.Helper()
	raw, err := lark.Card(c)
	if err != nil {
		t.Fatal(err)
	}
	var card struct {
		Body struct {
			Elements []struct {
				Tag     string `json:"tag"`
				Columns []struct {
					Elements []struct {
						Behaviors []struct {
							Type  string            `json:"type"`
							Value map[string]string `json:"value"`
						} `json:"behaviors"`
					} `json:"elements"`
				} `json:"columns"`
			} `json:"elements"`
		} `json:"body"`
	}
	if err := json.Unmarshal(raw, &card); err != nil {
		t.Fatal(err)
	}
	var out []map[string]string
	for _, e := range card.Body.Elements {
		for _, col := range e.Columns {
			for _, b := range col.Elements {
				for _, bh := range b.Behaviors {
					if bh.Type != "callback" {
						t.Fatalf("behavior %q", bh.Type)
					}
					out = append(out, bh.Value)
				}
			}
		}
	}
	return out
}

// Guard test (design「按钮回调」): every Lark button carries only the
// object ID and the option: approval_id and decision; task_id, round_id
// and put_back or not_now; task_id and stop; put_back_id and ai or mine;
// verify_id.
func TestButtonValuesCarryOnlyDesignFields(t *testing.T) {
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 12, 1, "kiro")
	ch := chatFor(1)
	f.notify(running(1, taskID, roundID, cardID, "读了 3 份会议记录"))
	approval := f.card(1, task.CardApproval, taskID)
	f.notify(scheduler.ApprovalCard{Chat: ch, CardID: approval, ApprovalID: 31, TaskID: taskID, Number: 12, State: "pending",
		Summary: "新增依赖（npm install）", RuleID: "ask.dependency", ExpiresAt: f.clock.Now().Add(30 * time.Minute)})
	f.notify(scheduler.TaskCard{Chat: ch, CardID: cardID, TaskID: taskID, Number: 12, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "周报写好了。", PutBack: task.PutBackOffered,
		Files: []scheduler.FileChange{{Path: "周报.md", Change: "added"}}, Elapsed: time.Minute})
	conflict := f.card(1, task.CardConflict, taskID)
	f.notify(scheduler.ConflictCard{Chat: ch, CardID: conflict, PutBackID: 41, TaskID: taskID, Number: 12,
		Conflicts: []putback.Conflict{{Path: "报价汇总.xlsx", Change: "modified", Exists: true, ModTime: f.clock.Now()}}})
	v, err := f.n.Verify(context.Background(), VerifyCard{Chat: ch, VerifyID: "v-7", State: VerifyUpdated, At: f.clock.Now()})
	if err != nil {
		t.Fatal(err)
	}
	want := map[string][]map[string]string{
		"running":  {{"task_id": itoa(taskID), "action": "stop"}},
		"approval": {{"approval_id": "31", "decision": "approve"}, {"approval_id": "31", "decision": "decline"}},
		"done": {{"task_id": itoa(taskID), "round_id": itoa(roundID), "action": "put_back"},
			{"task_id": itoa(taskID), "round_id": itoa(roundID), "action": "not_now"}},
		"conflict": {{"put_back_id": "41", "choice": "ai"}, {"put_back_id": "41", "choice": "mine"}},
		"verify":   {{"verify_id": "v-7"}},
	}
	got := map[string][]map[string]string{}
	for _, c := range f.outs[Lark].ok() {
		name := ""
		switch {
		case c.card.Title == "正在做":
			name = "running"
		case strings.HasPrefix(c.card.Title, "等你确认："):
			name = "approval"
		case c.card.Title == "做完了":
			name = "done"
		case c.card.Title == "放回前要你选":
			name = "conflict"
		case strings.HasPrefix(c.card.Title, "验通"):
			name = "verify"
		}
		got[name] = larkValues(t, c.card)
	}
	if v.PlatformID == "" {
		t.Fatal("the verification card has no platform ID")
	}
	for name, w := range want {
		if !reflect.DeepEqual(got[name], w) {
			t.Errorf("%s card buttons %v, want %v", name, got[name], w)
		}
		for _, value := range got[name] {
			cb, err := lark.ParseValue(anyMap(value))
			if err != nil {
				t.Errorf("%s: %v does not parse back: %v", name, value, err)
			}
			back, _ := lark.Value(cb)
			if !reflect.DeepEqual(back, value) {
				t.Errorf("%s: %v round-trips to %v", name, value, back)
			}
		}
	}
}

func anyMap(m map[string]string) map[string]any {
	out := make(map[string]any, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

// Guard test: the file list puts deletions first (red on Lark, marked on
// DingTalk), lists at most 5 and counts them when there are more.
func TestFileListDeletesFirstAndCount(t *testing.T) {
	files := []scheduler.FileChange{
		{Path: "b.md", Change: "modified"}, {Path: "a.md", Change: "added"}, {Path: "z-old.pdf", Change: "deleted"},
		{Path: "c.md", Change: "modified"}, {Path: "new/x.md", Change: "added"}, {Path: "old.xlsx", Change: "deleted"},
		{Path: "d.md", Change: "modified"}, {Path: "y.md", Change: "added"},
	}
	for _, b := range []int64{1, 2} {
		f := newFixture(t)
		taskID, roundID, cardID := f.newTask(b, 13, 1, "kiro")
		f.notify(scheduler.TaskCard{Chat: chatFor(b), CardID: cardID, TaskID: taskID, Number: 13, RoundID: roundID, Executor: task.Kiro,
			Kind: task.KindPlain, State: scheduler.CardDone, Reply: "找到 7 组重复文件。", PutBack: task.PutBackOffered, Files: files,
			Elapsed: 40 * time.Second})
		body := f.outs[chatFor(b).Channel].ok()[0].card.Body
		var list []string
		for _, l := range strings.Split(body, "\n") {
			if l = decode(strings.TrimSuffix(l, "  ")); strings.Contains(l, "　") || strings.Contains(l, "…还有") {
				list = append(list, l)
			}
		}
		wantLark := []string{
			"<font color='red'>− 删除　old.xlsx</font>", "<font color='red'>− 删除　z-old.pdf</font>",
			"<font color='green'>+ 新建　a.md</font>", "<font color='green'>+ 新建　new/x.md</font>",
			"<font color='green'>+ 新建　y.md</font>", "<font color='grey'>…还有 3 个（共 8 个：新建 3、修改 3、删除 2）</font>",
		}
		wantDing := []string{"**− 删除**　old.xlsx", "**− 删除**　z-old.pdf", "+ 新建　a.md", "+ 新建　new/x.md", "+ 新建　y.md",
			"…还有 3 个（共 8 个：新建 3、修改 3、删除 2）"}
		want := wantLark
		if b == 2 {
			want = wantDing
		}
		if !reflect.DeepEqual(list, want) {
			t.Fatalf("%s file list:\n%s\nwant:\n%s", chatFor(b).Channel, strings.Join(list, "\n"), strings.Join(want, "\n"))
		}
	}
	// Five or fewer: no count.
	f := newFixture(t)
	taskID, roundID, cardID := f.newTask(1, 14, 1, "kiro")
	f.notify(scheduler.TaskCard{Chat: chatFor(1), CardID: cardID, TaskID: taskID, Number: 14, RoundID: roundID, Executor: task.Kiro,
		Kind: task.KindPlain, State: scheduler.CardDone, Reply: "好了。", PutBack: task.PutBackOffered, Files: files[:5]})
	if body := f.outs[Lark].ok()[0].card.Body; strings.Contains(body, "…还有") {
		t.Fatalf("a count for five files:\n%s", body)
	}
}
