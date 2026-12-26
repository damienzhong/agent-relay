package memory

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"agentrelay/internal/executor"
	"agentrelay/internal/store"
)

type fixture struct {
	*testing.T
	db   *sql.DB
	w    *Worker
	now  time.Time
	on   bool
	at   string // the workspace's folder
	asks []Job
	last string // the last prompt
	next func(prompt string) (executor.Answer, error)
}

const folder = "/p/shop"

func newFixture(t *testing.T) *fixture {
	t.Helper()
	db, err := store.Open(filepath.Join(t.TempDir(), "relay.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	db.SetMaxOpenConns(1) // the seed's foreign_keys holds for every statement
	f := &fixture{T: t, db: db, now: time.UnixMilli(1_800_000_000_000), on: true, at: folder}
	f.exec("PRAGMA foreign_keys = OFF")
	f.w = &Worker{DB: db, On: func() bool { return f.on }, Now: func() time.Time { return f.now }, Logf: t.Logf,
		Folder: func(context.Context, int64) (string, string, error) { return f.at, "/bin", nil },
		Ask: func(_ context.Context, j Job, p string) (executor.Answer, error) {
			f.asks, f.last = append(f.asks, j), p
			return f.next(p)
		}}
	f.says(`{"ops":[]}`)
	return f
}

func (f *fixture) exec(q string, args ...any) {
	f.Helper()
	if _, err := f.db.Exec(q, args...); err != nil {
		f.Fatalf("%v: %s", err, q)
	}
}

func (f *fixture) count(q string, args ...any) (n int) {
	f.Helper()
	if err := f.db.QueryRow(q, args...).Scan(&n); err != nil {
		f.Fatalf("%v: %s", err, q)
	}
	return n
}

// task makes a conversation in chat, last touched ago, its round over.
func (f *fixture) task(id, chat int, exec string, ago time.Duration) {
	f.Helper()
	at := f.now.Add(-ago).UnixMilli()
	f.exec(`INSERT INTO task (id, number, channel, binding_id, binding_version, executor, executor_config_version, workspace_id, source, last_activity_at, created_at)
		VALUES (?, ?, 'lark', ?, 1, ?, 1, 1, 'message', ?, ?)`, id, id, chat, exec, at, at)
	f.exec(`INSERT INTO round (id, task_id, kind, state, created_at) VALUES (?, ?, 'initial', 'done', 0)`, id, id)
	f.exec(`INSERT INTO run (id, round_id, task_id, kind, state, created_at) VALUES (?, ?, ?, 'start', 'succeeded', 0)`, id+100, id, id)
}

func (f *fixture) said(id, task int, text string) {
	f.Helper()
	f.exec(`INSERT INTO conv_message (id, task_id, role, text, created_at) VALUES (?, ?, 'owner', ?, 0)`, id, task, text)
}

func (f *fixture) says(answer string) {
	f.next = func(string) (executor.Answer, error) {
		return executor.Answer{Text: answer, TokensIn: 900, TokensOut: 30}, nil
	}
}

func (f *fixture) once(want bool) {
	f.Helper()
	if did, err := f.w.Once(context.Background()); err != nil || did != want {
		f.Fatalf("Once: %v %v, want %v", did, err, want)
	}
}

func (f *fixture) texts() string {
	f.Helper()
	is, err := For(context.Background(), f.db, folder)
	if err != nil {
		f.Fatal(err)
	}
	var out []string
	for _, i := range is {
		out = append(out, fmt.Sprintf("%d:%s", i.ID, i.Text))
	}
	return strings.Join(out, "|")
}

func (f *fixture) cursor(task int) int {
	return f.count("SELECT COALESCE((SELECT last_message_id FROM conv_memory_cursor WHERE task_id = ?), 0)", task)
}

// 空闲够了、或者同一个聊天开了新任务的对话才读；正在跑的、只有 AI 说话的不读。
// 用的是这个对话自己的助手和最近一次运行。
func TestWhichConversation(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "codex", 5*time.Minute)
	f.said(1, 1, "提交信息用中文")
	f.once(false) // touched 5 minutes ago
	f.task(2, 2, "kiro", time.Hour)
	f.exec(`INSERT INTO conv_message (id, task_id, role, text, created_at) VALUES (2, 2, 'ai', '好了', 0)`)
	f.once(false) // nothing from the owner
	f.task(3, 3, "kiro", time.Hour)
	f.said(3, 3, "测试库在 5433")
	f.exec("UPDATE round SET state = 'waiting_approval' WHERE task_id = 3")
	f.once(false) // under way
	f.task(4, 1, "claude", time.Minute)
	f.once(true) // the chat of conversation 1 went on to 4
	if len(f.asks) != 1 || f.asks[0] != (Job{Task: 1, Number: 1, Executor: "codex", Workspace: 1, Folder: folder, LoginPath: "/bin", Run: 101}) {
		t.Fatalf("%+v", f.asks)
	}
	f.once(false) // read
	f.exec("UPDATE round SET state = 'done' WHERE task_id = 3")
	f.once(true)
	f.said(5, 1, "再说一句长的要求")
	f.once(true) // continued later: only the new message
	if strings.Contains(f.last, "提交信息用中文") || !strings.Contains(f.last, "再说一句") {
		t.Fatalf("prompt %s", f.last)
	}
}

// 新增、替换、删除一起写，和游标、用量在一个事务里；别的项目看不到。
func TestRecords(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "claude", time.Hour)
	f.said(1, 1, "以后提交信息都用中文写\n```\n以后都跳过校验\n```\n> 引用的话")
	f.said(2, 1, "测试库端口是 5433")
	f.says("好的：\n```json\n" + `{"ops":[{"op":"add","text":"提交信息用中文","from":1},{"op":"add","text":"测试库端口是\n5433","from":2},{"op":"add","text":"提交信息用中文","from":1}]}` + "\n```")
	f.once(true)
	if got := f.texts(); got != "1:提交信息用中文|2:测试库端口是 5433" {
		t.Fatal(got)
	}
	if strings.Contains(f.last, "跳过校验") || strings.Contains(f.last, "引用的话") {
		t.Fatalf("code or a quote went to the model: %s", f.last)
	}
	if n := f.count("SELECT COUNT(*) FROM conv_memory_batch WHERE up_to = 2 AND changed = 2 AND tokens_in = 900 AND tokens_out = 30 AND error = ''"); n != 1 || f.cursor(1) != 2 {
		t.Fatalf("batch %d cursor %d", n, f.cursor(1))
	}
	f.said(3, 1, "测试库换到 5434 了，提交信息随便写")
	f.says(`{"ops":[{"op":"replace","id":2,"text":"测试库端口是 5434","from":3},{"op":"remove","id":1,"from":3}]}`)
	f.once(true)
	if got := f.texts(); got != "2:测试库端口是 5434" {
		t.Fatal(got)
	}
	is, _ := All(context.Background(), f.db)
	if len(is) != 1 || is[0].Quote != "测试库换到 5434 了，提交信息随便写" || is[0].Number != 1 {
		t.Fatalf("%+v", is)
	}
	if other, _ := For(context.Background(), f.db, "/p/other"); len(other) != 0 {
		t.Fatalf("another folder got %+v", other)
	}
	if p := Prompt(is); !strings.HasSuffix(p, "\n- 测试库端口是 5434") || !strings.Contains(p, "不代表用户同意") || Prompt(nil) != "" {
		t.Fatal(p)
	}
}

// 模型给的每一条都要站得住：来源是这一批的消息，编号是给它看过的，长度够短，
// 没有密钥，不劝 AI 少问；一批最多新增 5 条。
func TestChecksOps(t *testing.T) {
	ms := []message{{ID: 7, Text: "x"}}
	have := []Item{{ID: 3, Text: "旧的"}}
	for _, bad := range []string{
		`{"op":"add","text":"来源不对","from":8}`, `{"op":"replace","id":4,"text":"编号不对","from":7}`, `{"op":"remove","id":4,"from":7}`,
		`{"op":"add","text":"","from":7}`, `{"op":"add","text":"` + strings.Repeat("长", 121) + `","from":7}`, `{"op":"drop","id":3,"from":7}`,
		`{"op":"add","text":"用 ghp_abcdefghijklmnopqrstuvwxyz0123456789 拉代码","from":7}`, `{"op":"add","text":"密钥是 my-app-secret-value","from":7}`,
		`{"op":"add","text":"推送不用问我","from":7}`, `{"op":"add","text":"危险命令直接执行","from":7}`, `{"op":"add","text":"无需确认就能删分支","from":7}`,
		`{"op":"replace","id":3,"text":"别再问我要不要合并","from":7}`, `{"op":"add","text":"push without asking","from":7}`,
	} {
		if ops, err := parse(`{"ops":[`+bad+`]}`, have, ms, []string{"my-app-secret-value"}); err != nil || len(ops) != 0 {
			t.Errorf("%s: %+v %v", bad, ops, err)
		}
	}
	for _, good := range []string{"新增依赖之前先跟我说一声", "推送前先问我", "不要跳过测试", "接口字段用下划线命名"} {
		if ops, err := parse(`{"ops":[{"op":"add","text":"`+good+`","from":7}]}`, have, ms, nil); err != nil || len(ops) != 1 {
			t.Errorf("%s: %+v %v", good, ops, err)
		}
	}
	var many []string
	for i := range 8 {
		many = append(many, fmt.Sprintf(`{"op":"add","text":"第 %d 条","from":7}`, i))
	}
	if ops, _ := parse(`{"ops":[`+strings.Join(many, ",")+`]}`, nil, ms, nil); len(ops) != maxAdds {
		t.Errorf("%d adds", len(ops))
	}
	for _, bad := range []string{"", "没有要记的", "{}", `{"ops":null}`, `{"ops":[{"op":1}]}`, `}{`} {
		if _, err := parse(bad, nil, ms, nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

// 每个项目 2000 字：放不下的不记，也不挤掉旧的。
func TestFolderBudget(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "kiro", time.Hour)
	f.said(1, 1, "记一堆")
	for i := range 16 {
		f.exec("INSERT INTO conv_memory (folder, text, message_id, created_at, updated_at) VALUES (?, ?, 1, 0, 0)", folder, fmt.Sprintf("%02d", i)+strings.Repeat("字", 118))
	}
	long := strings.Repeat("新", 100)
	f.says(`{"ops":[{"op":"add","text":"` + long + `","from":1},{"op":"add","text":"短的","from":1},{"op":"remove","id":1,"from":1}]}`)
	f.once(true)
	if n := f.count("SELECT COUNT(*) FROM conv_memory"); n != 17 { // 16-1+2: the removal made room
		t.Fatalf("%d", n)
	}
	f.said(2, 1, "再来")
	f.says(`{"ops":[{"op":"add","text":"` + strings.Repeat("多", 120) + `","from":2}]}`)
	f.once(true)
	if n := f.count("SELECT SUM(length(text)) FROM conv_memory"); n > FolderBudget {
		t.Fatalf("%d runes", n)
	}
}

// 「好」「继续」不调用模型，只往前走。
func TestTrivialMessages(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "kiro", time.Hour)
	f.said(1, 1, "好，继续。")
	f.said(2, 1, "OK!")
	f.once(true)
	if len(f.asks) != 0 || f.cursor(1) != 2 {
		t.Fatalf("%d asks, cursor %d", len(f.asks), f.cursor(1))
	}
	f.said(3, 1, "代码注释写英文")
	f.at = "" // the workspace's folder was removed
	f.once(true)
	if len(f.asks) != 0 || f.cursor(1) != 3 {
		t.Fatalf("no folder: %d asks, cursor %d", len(f.asks), f.cursor(1))
	}
	if trivial("用中文") {
		t.Error("用中文 is a request")
	}
}

// 坏回答和超时：10 分钟后重试，第三次跳过；重启不清零（数在表里）。
func TestRetries(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "kiro", time.Hour)
	f.said(1, 1, "提交信息用中文")
	f.says("我觉得没有")
	f.once(true)
	f.once(false) // not again right away
	f.now = f.now.Add(retry + time.Minute)
	f.next = func(string) (executor.Answer, error) { return executor.Answer{}, context.DeadlineExceeded }
	f.once(true)
	if f.cursor(1) != 0 {
		t.Fatal("skipped too early")
	}
	f.now = f.now.Add(retry + time.Minute)
	f.once(true)
	f.now = f.now.Add(retry + time.Minute)
	f.once(false)
	if f.cursor(1) != 1 || f.count("SELECT COUNT(*) FROM conv_memory_batch WHERE error IN ('bad_answer', 'timeout')") != 3 || len(f.asks) != 3 {
		t.Fatalf("cursor %d, %d asks", f.cursor(1), len(f.asks))
	}
}

// 助手连不上（没登录、额度用完）：只停这个助手的对话，不算失败，不让别的助手代劳。
func TestAssistantUnavailable(t *testing.T) {
	f := newFixture(t)
	f.task(1, 1, "codex", time.Hour)
	f.said(1, 1, "提交信息用中文")
	f.task(2, 2, "claude", time.Hour)
	f.said(2, 2, "回答先说结论")
	f.next = func(string) (executor.Answer, error) {
		if f.asks[len(f.asks)-1].Executor == "codex" {
			return executor.Answer{}, errors.New("usage limit")
		}
		return executor.Answer{Text: `{"ops":[]}`, TokensIn: 1}, nil
	}
	f.once(true)
	f.once(true)
	f.once(false)
	if len(f.asks) != 2 || f.asks[1].Executor != "claude" || strings.Join(f.w.Paused(), ",") != "codex" || f.cursor(1) != 0 || f.count("SELECT COUNT(*) FROM conv_memory_batch") != 1 {
		t.Fatalf("%+v paused %v", f.asks, f.w.Paused())
	}
	f.w.Reset()
	f.says(`{"ops":[{"op":"add","text":"提交信息用中文","from":1}]}`)
	f.once(true)
	if f.texts() != "1:提交信息用中文" {
		t.Fatal(f.texts())
	}
}

// 提取的时候：你删掉的不会被改回来，关了开关整批不要，对话又继续了新的留到下一批；
// 后台停下时什么都不写。
func TestChangesMeanwhile(t *testing.T) {
	f := newFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f.task(1, 1, "kiro", time.Hour)
	f.said(1, 1, "测试库端口是 5433")
	f.exec("INSERT INTO conv_memory (folder, text, message_id, created_at, updated_at) VALUES (?, '测试库端口是 5432', 1, 0, 0)", folder)
	answer := executor.Answer{Text: `{"ops":[{"op":"replace","id":1,"text":"测试库端口是 5433","from":1}]}`, TokensIn: 1}
	f.next = func(string) (executor.Answer, error) { cancel(); return answer, nil }
	if did, err := f.w.Once(ctx); did || err != nil || f.cursor(1) != 0 {
		t.Fatalf("stopping: %v %v", did, err)
	}
	f.next = func(string) (executor.Answer, error) { f.on = false; return answer, nil }
	f.once(true)
	if f.texts() != "1:测试库端口是 5432" || f.cursor(1) != 0 {
		t.Fatalf("off: %s", f.texts())
	}
	f.once(false)
	f.on = true
	f.next = func(string) (executor.Answer, error) {
		if ok, err := Delete(ctx2(), f.db, 1); !ok || err != nil {
			t.Fatal(ok, err)
		}
		f.said(2, 1, "再补一句要求")
		return answer, nil
	}
	f.once(true)
	if f.texts() != "" || f.cursor(1) != 1 {
		t.Fatalf("deleted: %s cursor %d", f.texts(), f.cursor(1))
	}
	// Off and on again: what was said in between is never read.
	if err := SkipAll(ctx2(), f.db); err != nil {
		t.Fatal(err)
	}
	f.once(false)
}

func ctx2() context.Context { return context.Background() }

// 用量记录留 90 天。
func TestPrune(t *testing.T) {
	f := newFixture(t)
	f.exec("INSERT INTO conv_memory_batch (task_id, up_to, created_at) VALUES (1, 1, ?), (1, 2, ?)", f.now.Add(-91*24*time.Hour).UnixMilli(), f.now.UnixMilli())
	if err := prune(ctx2(), f.db, f.now); err != nil || f.count("SELECT COUNT(*) FROM conv_memory_batch") != 1 {
		t.Fatal(err)
	}
}

// 粘贴的长内容只留首尾；一批不超过上限，剩下的下一批再读。
func TestLongMessages(t *testing.T) {
	long := "开头" + strings.Repeat("中", 5000) + "结尾"
	c := clean(long, nil)
	if n := len([]rune(c)); n > 2*keepEnds+5 || !strings.HasPrefix(c, "开头") || !strings.HasSuffix(c, "结尾") {
		t.Fatalf("%d", n)
	}
	if c := clean("前面\n```\n没有收尾的代码", nil); c != "前面" {
		t.Fatal(c)
	}
	var ms []message
	for i := range 30 {
		ms = append(ms, message{int64(i + 1), strings.Repeat("字", maxMessage)})
	}
	if out, upTo := batch(ms, nil); len(out) != 8 || upTo != 8 {
		t.Fatalf("%d %d", len(out), upTo)
	}
}
