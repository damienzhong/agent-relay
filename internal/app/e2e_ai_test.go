package app_test

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/executor/executortest"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// scriptedAI is the executortest fixture of one executor, driven by
// directives in the owner's message, one per line:
//
//	写 <path> <content>   write a file in the workspace (judged, with the file change reported)
//	删 <path>             delete a file in the copy
//	问 <command>          ask to run a command (judged by Policy)
//	等 <name>             wait until release(name) or cancellation
//	测试 <exit code>      report `go test ./...` with that exit code
//	发 <path>             name a file of the copy to send back (【文件】)
//
// Kiro-style (ID kiro): an ask-first judgement pauses the run; the
// continuation run (主人已同意 / 主人没有同意) goes on from the asked line.
// Codex-style (ID codex): the judgement blocks until the owner decides.
// A replay (the restart note) skips 等.
type scriptedAI struct {
	*executortest.Executor
	mu      sync.Mutex
	gates   map[string]chan struct{}
	resume  map[int64][]string // Kiro: the lines left at the pause, by task number
	judged  []executor.Judgement
	prompts []string
}

func newAI(id executor.ID) *scriptedAI {
	ai := &scriptedAI{Executor: executortest.New(id), gates: map[string]chan struct{}{}, resume: map[int64][]string{}}
	ai.Script = ai.run
	return ai
}

func (ai *scriptedAI) gate(name string) chan struct{} {
	ai.mu.Lock()
	defer ai.mu.Unlock()
	g := ai.gates[name]
	if g == nil {
		g = make(chan struct{})
		ai.gates[name] = g
	}
	return g
}

// release lets 等 <name> go on.
func (ai *scriptedAI) release(name string) { close(ai.gate(name)) }

func (ai *scriptedAI) judgements() []executor.Judgement {
	ai.mu.Lock()
	defer ai.mu.Unlock()
	return append([]executor.Judgement(nil), ai.judged...)
}

func (ai *scriptedAI) allPrompts() []string {
	ai.mu.Lock()
	defer ai.mu.Unlock()
	return append([]string(nil), ai.prompts...)
}

func (ai *scriptedAI) run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	ai.mu.Lock()
	ai.prompts = append(ai.prompts, req.Prompt)
	ai.mu.Unlock()
	session := req.SessionID
	if session == "" {
		session = string(ai.ID()) + "-session-" + strconv.FormatInt(req.Task, 10)
	}
	res := executor.Result{Outcome: executor.Succeeded, SessionID: session}
	lines := strings.Split(req.Prompt, "\n")
	replay := strings.HasPrefix(req.Prompt, task.ReplayNote)
	cont := strings.HasPrefix(req.Prompt, "主人已同意：") || strings.HasPrefix(req.Prompt, "主人没有同意：")
	if cont {
		ai.mu.Lock()
		lines = ai.resume[req.Task]
		delete(ai.resume, req.Task)
		ai.mu.Unlock()
		if len(lines) > 0 && (strings.HasPrefix(req.Prompt, "主人没有同意：") || strings.Contains(req.Prompt, "已代为执行")) {
			lines = lines[1:] // declined, or AgentRelay pushed for the AI: the asked line is done
		}
	}
	var reply []string
	cb.OnOutput()
	cb.OnStep(executor.Step{Text: "读了任务"})
	for i, l := range lines {
		word, arg, _ := strings.Cut(strings.TrimSpace(l), " ")
		switch word {
		case "写":
			name, content, _ := strings.Cut(arg, " ")
			p := filepath.Join(req.Workspace, name)
			change := executor.ChangeModified
			if _, err := os.Stat(p); os.IsNotExist(err) {
				change = executor.ChangeAdded
			}
			j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Executor: string(ai.ID()), Kind: policy.KindWrite,
				Paths: []string{p}, Cwd: req.Workspace}, Changes: []executor.FileChange{{Path: p, Change: change}}})
			if j.Verdict == executor.Accept {
				if err := os.MkdirAll(filepath.Dir(p), 0o755); err == nil {
					_ = os.WriteFile(p, []byte(content+"\n"), 0o644)
				}
			}
			cb.OnOutput()
			cb.OnStep(executor.Step{Text: "改了 " + name})
		case "删":
			p := filepath.Join(req.Workspace, arg)
			j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Executor: string(ai.ID()), Kind: policy.KindDelete,
				Paths: []string{p}, Cwd: req.Workspace}, Changes: []executor.FileChange{{Path: p, Change: executor.ChangeDeleted}}})
			if j.Verdict == executor.Accept {
				_ = os.Remove(p)
			}
			cb.OnStep(executor.Step{Text: "删了 " + arg})
		case "问":
			cb.OnOutput()
			j := cb.OnJudge(ctx, executor.ActionRequest{Action: policy.Action{Executor: string(ai.ID()), Kind: policy.KindCommand,
				Command: arg, Cwd: req.Workspace}})
			ai.mu.Lock()
			ai.judged = append(ai.judged, j)
			if j.Paused {
				ai.resume[req.Task] = append([]string(nil), lines[i:]...)
			}
			ai.mu.Unlock()
			switch {
			case j.Verdict == executor.Cancel || ctx.Err() != nil:
				return executor.Result{Outcome: executor.Cancelled, SessionID: session}, nil
			case j.Paused:
				return executor.Result{Outcome: executor.PausedForApproval, SessionID: session, Reply: "要先问主人"}, nil
			case j.Verdict == executor.Accept:
				reply = append(reply, "做了："+arg)
			default:
				reply = append(reply, "没做："+arg)
			}
		case "等":
			if replay {
				continue
			}
			cb.OnStep(executor.Step{Text: "在跑 " + arg})
			select {
			case <-ai.gate(arg):
			case <-ctx.Done():
				return executor.Result{Outcome: executor.Cancelled, SessionID: session}, nil
			}
		case "测试":
			code, _ := strconv.Atoi(arg)
			res.Test = executor.RecognizeTest("go test ./...", code)
			cb.OnStep(executor.Step{Text: "跑了 go test"})
		case "发":
			reply = append(reply, "【文件】"+filepath.Join(req.Workspace, arg))
		}
	}
	if ctx.Err() != nil {
		return executor.Result{Outcome: executor.Cancelled, SessionID: session}, nil
	}
	head := "做完了"
	if replay {
		head = "重放后做完了"
	}
	res.Reply = strings.Join(append([]string{head}, reply...), "\n")
	return res, nil
}
