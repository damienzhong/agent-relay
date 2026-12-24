package scheduler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/redact"
	"agentrelay/internal/task"
)

// The console's 对话 (v7 第 2 步): a message typed on the computer goes
// the way a message on the phone goes (task.Submit, a round, the task card
// in the chat), so the phone and the console show the same conversation.
// What the owner said and how each round ended are stored for the console
// (task.AddOwnerMessage, task.SetAIMessage).

// ConsoleMessage is a message from the console's 对话.
type ConsoleMessage struct {
	// Key makes a resend of the same message (a retry after a lost answer)
	// a duplicate: the console makes one per message.
	Key string
	// TaskID continues that conversation; 0 starts a new one in
	// WorkspaceID (0: the chat's current workspace).
	TaskID      int64
	WorkspaceID int64
	Text        string
	Files       []attachments.LocalFile
}

// ConsoleSent is where a console message went.
type ConsoleSent struct {
	TaskID    int64
	Number    int64
	Duplicate bool
	// Refused names the files that were not taken, with why.
	Refused []attachments.Refusal
}

// ConsoleRefused is a message the console could not send, in words for
// the owner (what happened and what to do).
type ConsoleRefused string

func (e ConsoleRefused) Error() string { return string(e) }

// localStager stages files the console uploaded (attachments.Service).
type localStager interface {
	StageLocal(files []attachments.LocalFile) attachments.Staged
}

// SendConsole carries out a message from the console's 对话 on the chat of
// bindingID. A new conversation and a follow-up both leave the chat's
// current task as it is.
func (s *Scheduler) SendConsole(ctx context.Context, bindingID int64, m ConsoleMessage) (ConsoleSent, error) {
	if s.isClosed() {
		return ConsoleSent{}, ConsoleRefused("AgentRelay 的后台正在停下，等它重新启动后再发。")
	}
	chat, err := s.chat(ctx, bindingID)
	if err != nil {
		return ConsoleSent{}, err
	}
	prompt := strings.TrimSpace(m.Text)
	if prompt == "" && len(m.Files) > 0 {
		prompt = attachmentOnlyPrompt
	}
	if prompt == "" {
		return ConsoleSent{}, ConsoleRefused("先写一句要做什么。")
	}
	in := task.MessageInput{DedupKey: "console:" + m.Key, BindingID: bindingID, Prompt: prompt, TaskID: m.TaskID,
		ForceNew: m.TaskID == 0, Console: true, WorkspaceID: m.WorkspaceID}
	var staged attachments.Staged
	if len(m.Files) > 0 {
		st, ok := s.cfg.Attachments.(localStager)
		if !ok {
			return ConsoleSent{}, ConsoleRefused("这台 Mac 上现在收不了文件，先只发文字。")
		}
		staged = st.StageLocal(m.Files)
		in.Attachments = staged.Manifest
	}
	out, err := s.store.Submit(ctx, in)
	if (out.Duplicate || out.RoundID == 0) && staged.Manifest != "" {
		s.cfg.Attachments.Discard(staged.Manifest)
	}
	if out.Duplicate {
		return ConsoleSent{TaskID: out.TaskID, Number: out.Number, Duplicate: true}, nil
	}
	if err != nil {
		return ConsoleSent{}, consoleRefusal(err, out)
	}
	var notes []string
	if gap, ok, err := s.store.TakeOfflineGap(ctx); err != nil {
		s.logf("scheduler: offline gap: %v", err)
	} else if ok {
		notes = append(notes, fmt.Sprintf("%s%d-%d", NoteOfflinePrefix, gap.From.UnixMilli(), gap.To.UnixMilli()))
	}
	s.newRound(ctx, chat, "", task.ConvConsole, prompt, out, notes...)
	return ConsoleSent{TaskID: out.TaskID, Number: out.Number, Refused: staged.Refused}, nil
}

// consoleRefusal says why a message was not taken, as the chat's replies
// do (ReplyIntakePaused, ReplyLinePaused…).
func consoleRefusal(err error, out task.Intake) error {
	switch {
	case errors.Is(err, task.ErrIntakePaused):
		return ConsoleRefused("已暂停接活，这条没有做。在「设置 → 通用」里打开「接活」后再发。")
	case errors.Is(err, task.ErrLinePaused):
		return ConsoleRefused("线路暂停了，要先回到电脑前处理：去「设置 → 连接」看是哪一项，处理好后再发。")
	case errors.Is(err, task.ErrKindUnverified):
		return ConsoleRefused("这个文件夹的 AI 助手还没有通过验通，去「设置 → 连接」验一次再发。")
	case errors.Is(err, task.ErrExecutorLogin):
		return ConsoleRefused("这个文件夹的 AI 助手登录过期了，去「设置 → 连接」重新登录再发。")
	case errors.Is(err, task.ErrNoWorkspaceFor), errors.Is(err, task.ErrNoWorkspace):
		return ConsoleRefused("还没有选文件夹，在输入框旁边选一个项目再发。")
	case errors.Is(err, task.ErrWorkspaceRemoved):
		return ConsoleRefused("这个对话的文件夹已经从工作区里去掉了，开一个新对话、换一个项目再发。")
	case errors.Is(err, task.ErrNotFound):
		return ConsoleRefused("找不到这个对话了，刷新一下再试。")
	}
	return err
}

// answerEvidence is what AgentRelay itself saw in a round, stored with
// the AI's answer for the console's 证据 (the model's own details are in
// the answer's 「## 证据」 part).
type answerEvidence struct {
	Test       *evidenceTest   `json:"test,omitempty"`
	Files      []FileChange    `json:"files,omitempty"`
	FilesTotal int             `json:"files_total,omitempty"`
	Branch     string          `json:"branch,omitempty"`
	Proxies    []evidenceProxy `json:"proxies,omitempty"`
	NotSent    []string        `json:"not_sent,omitempty"`
	Model      string          `json:"model,omitempty"`
	Effort     string          `json:"effort,omitempty"`
	ElapsedMs  int64           `json:"elapsed_ms,omitempty"`
	Credits    float64         `json:"credits,omitempty"`
	ErrorCode  string          `json:"error_code,omitempty"`
	// Steps is how many steps the round took and StepList its last few
	// (screened, one line each): 对话 folds them into 「已完成 N 个步骤」.
	Steps    int      `json:"steps,omitempty"`
	StepList []string `json:"step_list,omitempty"`
	// CtxPct is the session's context usage (0–100) the round's latest run
	// reported, for the status under 对话's message box; nil when none did.
	CtxPct *float64 `json:"ctx_pct,omitempty"`
}

type evidenceTest struct {
	Command  string `json:"command"`
	ExitCode int    `json:"exit_code"`
}

type evidenceProxy struct {
	Kind   string `json:"kind"`
	Branch string `json:"branch"`
	State  string `json:"state"`
	Result string `json:"result,omitempty"`
}

// stepLine is a step as 证据 keeps it: screened, its first line, at most
// 120 runes.
func stepLine(s string) string {
	s = redact.Screen(s)
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		s = s[:i]
	}
	s = strings.TrimSpace(s)
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	return s
}

// maxEvidenceFiles bounds the files listed under 证据; the count covers all.
const maxEvidenceFiles = 30

// saveAnswer records how the round ended for the console's 对话.
func (s *Scheduler) saveAnswer(ctx context.Context, t task.TaskInfo, roundID int64, r task.RoundSummary, reply, reason string,
	files []FileChange, git *GitStats, e endDetails, notSent []attachments.Refusal, m roundMem, spent time.Duration) {
	ev := answerEvidence{FilesTotal: len(files), Model: m.model, Effort: m.effort, ElapsedMs: spent.Milliseconds(), Credits: r.Credits, ErrorCode: e.errorCode}
	if e.test != nil {
		ev.Test = &evidenceTest{Command: e.test.Command, ExitCode: e.test.ExitCode}
	}
	ev.Files = files
	if len(ev.Files) > maxEvidenceFiles {
		ev.Files = ev.Files[:maxEvidenceFiles]
	}
	if git != nil {
		ev.Branch = git.Branch
	}
	for _, p := range r.Proxies {
		ev.Proxies = append(ev.Proxies, evidenceProxy{Kind: p.Kind, Branch: p.Branch, State: p.State, Result: p.Result})
	}
	for _, n := range notSent {
		ev.NotSent = append(ev.NotSent, n.Name)
	}
	ev.Steps = m.stepsN
	for _, st := range m.steps {
		if st = stepLine(st); st != "" {
			ev.StepList = append(ev.StepList, st)
		}
	}
	if r.ContextKnown {
		pct := r.ContextPct
		ev.CtxPct = &pct
	}
	b, _ := json.Marshal(ev)
	if err := s.store.SetAIMessage(ctx, t.ID, roundID, reply, r.State, reason, string(b)); err != nil {
		s.logf("scheduler: answer of #%d: %v", t.Number, err)
	}
}
