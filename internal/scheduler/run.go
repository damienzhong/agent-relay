package scheduler

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"

	"agentrelay/internal/attachments"
	"agentrelay/internal/executor"
	"agentrelay/internal/executor/claude"
	"agentrelay/internal/executor/codexapp"
	"agentrelay/internal/executor/kiro"
	"agentrelay/internal/im"
	"agentrelay/internal/policy"
	"agentrelay/internal/task"
)

// outputEvery coalesces executor output lines into one RecordOutput per
// run and second; it only shifts the stuck check by as much.
const outputEvery = time.Second

// runState is a run being executed.
type runState struct {
	// shownModel is the default model a run without --model runs, for the
	// cards only (run.model stays empty: a continuation keeps kiro-cli's
	// default).
	shownModel string
	id         int64
	cancel     context.CancelFunc
	info       task.RunInfo
	chat       Chat
	work       prepared
	policy     *policy.Policy

	mu      sync.Mutex
	task    int64 // info.Task.ID once loaded, for taskRuns
	claimed bool
	pid     int // the executor process (Started), for ConfirmWorkSite
	blocked int // Codex judge calls held on an approval
	lastOut time.Time

	// dir and msg are the owner's directives and message without them;
	// model and effort what the run runs with; handedOff that it began a
	// new session after a handoff; routeReason and routeCredits the
	// automatic model choice.
	dir          directives
	msg          string
	model        string
	effort       string
	routeReason  string
	routeTier    string
	routeCredits float64
	// handoffIn and handoffOut are the tokens the handoff notes cost (a
	// custom model), added to the run's.
	handoffIn, handoffOut int64
	handedOff             bool
	// full: the run has the owner's 完全权限 (executor.Request.FullAccess).
	full bool
}

func (r *runState) isClaimed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.claimed
}

// startRun executes pending run id in the background, once. With a limit
// on how many run at once (Options.MaxRuns), a new round's run beyond it
// waits for a slot, its card 排队中; a Kiro continuation after an approval
// never waits (its round is already under way).
func (s *Scheduler) startRun(id int64) {
	if id == 0 {
		return
	}
	limit := s.options().MaxRuns
	cont := false
	if limit > 0 {
		if info, err := s.store.Run(context.Background(), id); err == nil {
			cont = info.Kind == task.RunKindApprovalContinue
		}
	}
	s.mu.Lock()
	if s.closed || s.stopping || s.runs[id] != nil {
		s.mu.Unlock()
		return
	}
	if limit > 0 && !cont && len(s.runs) >= limit {
		waiting := slices.Contains(s.waitSlot, id)
		if !waiting {
			s.waitSlot = append(s.waitSlot, id)
		}
		s.mu.Unlock()
		if !waiting {
			s.slotCard(id)
		}
		return
	}
	s.waitSlot = slices.DeleteFunc(s.waitSlot, func(x int64) bool { return x == id })
	ctx, cancel := context.WithCancel(s.ctx)
	rs := &runState{id: id, cancel: cancel}
	s.runs[id] = rs
	s.wg.Add(1)
	s.mu.Unlock()
	go func() {
		defer s.wg.Done()
		defer func() {
			cancel()
			s.mu.Lock()
			delete(s.runs, id)
			var next int64
			if len(s.waitSlot) > 0 {
				next = s.waitSlot[0]
			}
			s.mu.Unlock()
			s.startRun(next) // the first run waiting for a slot
		}()
		s.execute(ctx, rs)
	}()
}

// slotCard shows the round of a run waiting for a slot as 排队中.
func (s *Scheduler) slotCard(id int64) {
	ctx := context.Background()
	info, err := s.store.Run(ctx, id)
	if err != nil || info.State != "pending" {
		return
	}
	s.queuedCard(ctx, info.RoundID, "", NoteWaitingSlot)
}

// taskRuns lists the runs of task id this instance is executing.
func (s *Scheduler) taskRuns(id int64) []int64 {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []int64
	for runID, rs := range s.runs {
		if rs.taskID() == id {
			out = append(out, runID)
		}
	}
	return out
}

func (r *runState) taskID() int64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.task
}

// cancelRun cancels a run this instance executes; its executor stops the
// process and finish records it (cancelled or timed_out, from the round).
func (s *Scheduler) cancelRun(id int64) {
	s.mu.Lock()
	rs := s.runs[id]
	s.mu.Unlock()
	if rs != nil {
		rs.cancel()
	}
}

func (s *Scheduler) execute(ctx context.Context, rs *runState) {
	db := context.WithoutCancel(ctx)
	info, err := s.store.Run(db, rs.id)
	if err != nil {
		s.logf("scheduler: load run %d: %v", rs.id, err)
		return
	}
	if info.State != "pending" {
		return
	}
	rs.info = info
	rs.mu.Lock()
	rs.task = info.Task.ID
	rs.mu.Unlock()
	if rs.chat, err = s.chat(db, info.Task.BindingID); err != nil {
		s.logf("%v", err)
		return
	}
	ex, ok := s.cfg.Executors.Get(executor.ID(info.Task.Executor))
	if !ok {
		s.failPending(db, rs, ErrExecutorMissing)
		return
	}
	s.gitConfig.Do(func() {
		if _, err := executor.WriteGitConfig(s.cfg.AppData, s.cfg.Home); err != nil {
			s.logf("scheduler: git config: %v", err)
		}
	})
	p, code, err := s.prepare(db, info)
	if err != nil {
		s.logf("scheduler: workspace of #%d: %s: %v", info.Task.Number, code, err)
		s.failPending(db, rs, code)
		return
	}
	rs.work = p
	if rs.policy, err = s.policyFor(db, info, p); err != nil {
		s.logf("scheduler: policy of #%d: %v", info.Task.Number, err)
		s.failPending(db, rs, ErrStartFailed)
		return
	}
	trusted, err := s.store.TrustedKiroConfig(db)
	if err != nil {
		s.logf("scheduler: trusted Kiro configuration of #%d: %v", info.Task.Number, err)
		s.failPending(db, rs, ErrStartFailed)
		return
	}
	prompt, images := s.prompt(ctx, rs)
	req := executor.Request{
		Task: info.Task.Number, Run: rs.id, Workspace: p.workDir, Kind: executor.WorkspaceKind(info.Workspace.Kind),
		MoreFolders: moreFolders(info.Workspace), Inbox: p.inbox, SessionID: info.Task.SessionID, Prompt: prompt, Images: images,
		Env: executor.Env{Path: info.Workspace.LoginPath, Home: s.cfg.Home, User: s.cfg.User, TmpDir: s.cfg.TmpDir,
			Lang: s.cfg.Lang, DataDir: s.cfg.AppData, Proxy: s.netProxy(ctx)},
		Model: info.Model, Effort: info.Effort, TrustedConfig: trusted,
	}
	if ctx.Err() != nil { // stopped while preparing (a stop already ended the run) or shutting down
		if !s.isClosed() {
			s.failPending(db, rs, ErrStartFailed)
		}
		return
	}
	if s.triage(ctx, rs, ex, req) {
		return // a big job: the round ended with a proposal
	}
	req.FullAccess = s.options().FullAccess // every executor: like the owner at the Mac
	req.Loose = info.Task.Executor == task.Kiro && s.options().Loose
	rs.full = req.FullAccess
	s.editRound(info.RoundID, func(m *roundMem) { m.full = req.FullAccess })
	rs.model, rs.effort = req.Model, req.Effort
	if info.Task.Executor == task.Custom {
		s.routeCustom(ctx, rs, ex, &req)
	} else if !s.fallback(ctx, rs, &req) {
		s.route(ctx, rs, ex, &req)
	}
	if a, ok := ex.(Asker); ok && req.Model == "" && info.Task.Executor == task.Kiro {
		// No --model: the cards name the model kiro-cli runs by default.
		rs.shownModel = s.defaultModel(context.WithoutCancel(ctx), a, req)
	}
	if stop, ok := s.egress(ctx, rs, &req); !ok {
		s.failPending(db, rs, ErrStartFailed)
		return
	} else if stop != nil {
		defer stop()
	}
	ended, extra := s.handoff(ctx, rs, ex, &req, rs.dir)
	var res executor.Result
	var runErr error
	if ended != nil {
		res = *ended
	} else {
		res, runErr = ex.Run(ctx, req, s.callbacks(rs))
		res.Credits += extra
		res.InputTokens += rs.handoffIn
		res.OutputTokens += rs.handoffOut
	}
	if s.isClosed() {
		return // left running in the database: the next Recover replays it
	}
	s.finish(db, rs, res, runErr)
}

func (s *Scheduler) callbacks(rs *runState) executor.Callbacks {
	return executor.Callbacks{
		Started: func(pid int, startedAt time.Time) error {
			claim := s.store.Claim
			if rs.isClaimed() {
				claim = s.store.Reclaim // the round's process after the handoff's
			}
			if err := claim(context.Background(), rs.id, pid, startedAt); err != nil {
				return err
			}
			rs.mu.Lock()
			rs.claimed, rs.pid = true, pid
			rs.mu.Unlock()
			s.runningCard(context.Background(), rs)
			return nil
		},
		Step: func(st executor.Step) {
			if strings.TrimSpace(st.Text) == "" {
				return
			}
			s.editRound(rs.info.RoundID, func(m *roundMem) {
				m.steps = append(m.steps, st.Text)
				m.stepsN++
				if len(m.steps) > shownSteps {
					m.steps = append([]string(nil), m.steps[len(m.steps)-shownSteps:]...)
				}
			})
			s.runningCard(context.Background(), rs)
		},
		Output: func() {
			now := s.now()
			rs.mu.Lock()
			skip := !rs.lastOut.IsZero() && now.Sub(rs.lastOut) < outputEvery
			if !skip {
				rs.lastOut = now
			}
			rs.mu.Unlock()
			if skip {
				return
			}
			if err := s.store.RecordOutput(context.Background(), rs.id); err != nil {
				s.logf("scheduler: output of run %d: %v", rs.id, err)
			}
		},
		Judge: func(ctx context.Context, req executor.ActionRequest) executor.Judgement {
			return s.judge(ctx, rs, req)
		},
		Session: func(id string) {
			if id == rs.info.Task.SessionID {
				return
			}
			if err := s.store.SetSession(context.Background(), rs.info.Task.ID, id); err != nil {
				s.logf("scheduler: session of #%d: %v", rs.info.Task.Number, err)
			}
		},
	}
}

// prompt is what the run tells the AI: the round's message (with the
// restart note for a replay), or for a Kiro continuation the owner's
// decision (and PushProxy's result for an approved push). The first run of
// a round also gets messages Codex never received in the last round and
// the paths of the owner's files, which are moved into the task's inbox
// now (design「附件」: 下载在轮次启动前完成); images is the owner's images
// among them (Codex localImage).
func (s *Scheduler) prompt(ctx context.Context, rs *runState) (prompt string, images []string) {
	info := rs.info
	db := context.WithoutCancel(ctx)
	if info.Kind == task.RunKindApprovalContinue {
		return s.continuePrompt(ctx, rs), nil
	}
	rs.dir, rs.msg = parseDirectives(info.Prompt)
	prompt = rs.msg
	if msgs := s.takeUndelivered(info.Task.ID); len(msgs) > 0 {
		prompt = strings.Join(msgs, "\n") + "\n\n" + prompt
	}
	if info.Attachments != "" && s.cfg.Attachments != nil {
		rec, err := s.cfg.Attachments.Receive(db, attachments.ReceiveJob{Channel: rs.chat.Channel, TaskID: info.Task.ID,
			Number: info.Task.Number, RoundID: info.RoundID, Inbox: rs.work.inbox, Manifest: info.Attachments})
		if err != nil {
			s.logf("scheduler: attachments of #%d: %v", info.Task.Number, err)
		}
		for _, f := range rec.Files {
			prompt += "\n用户发来了文件：" + f.Path + "（只读）"
			if f.Kind == im.AttachmentImage {
				images = append(images, f.Path)
			}
		}
		for _, r := range rec.Refused {
			prompt += "\n用户发来的文件没有收到：" + r.Name + "（" + attachments.ReasonText(r.Reason) + "）"
		}
	}
	if s.cfg.Memory != nil && info.Task.SessionID == "" {
		// A new session: what the owner taught goes first. A resumed one
		// has it already.
		if m := s.cfg.Memory(db, rs.work.workDir, info.RoundID); m != "" {
			prompt = strings.TrimSpace(m) + "\n\n---\n\n" + prompt
		}
	}
	if sp, ok := s.cfg.Sessions.(SessionPrompts); ok {
		var notes []string
		prompt, notes = sp.Prompt(db, info, rs.work.workDir, prompt)
		if len(notes) > 0 {
			s.editRound(info.RoundID, func(m *roundMem) {
				for _, n := range notes {
					m.notes = addNote(m.notes, n)
				}
			})
		}
	}
	return prompt, images
}

func (s *Scheduler) takeUndelivered(taskID int64) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	msgs := s.undelivered[taskID]
	delete(s.undelivered, taskID)
	return msgs
}

// failPending ends a run that never got a process.
func (s *Scheduler) failPending(ctx context.Context, rs *runState, code string) {
	f, err := s.store.FailPending(ctx, rs.id, code)
	if errors.Is(err, task.ErrConflict) {
		return // stopped meanwhile: the stop ended the round
	}
	if err != nil {
		s.logf("scheduler: fail run %d: %v", rs.id, err)
		return
	}
	s.roundEnded(ctx, rs.info.Task.ID, f.RoundID, endDetails{errorCode: code})
	s.startRun(f.Next.RunID)
}

// resumeFailed reports whether an executor error code means the session
// to resume is gone (design「重启恢复」: start a new session in the same
// workspace instead): Codex thread/resume failed, or kiro-cli could not load
// the --resume-id session.
func resumeFailed(code string) bool {
	return code == codexapp.CodeResume || code == claude.CodeResume || code == kiro.ErrResumeFailed
}

// finish records how the run ended. Under the task lock, so that a stop or
// timeout either finds the round still running (and its reason wins) or
// ended. Nothing is committed or rolled back: what the run changed stays in
// the workspace (design「工作区」).
func (s *Scheduler) finish(ctx context.Context, rs *runState, res executor.Result, runErr error) {
	info := rs.info
	if runErr != nil {
		if !rs.isClaimed() {
			s.failPending(ctx, rs, ErrStartFailed)
			return
		}
		res = executor.Result{Outcome: executor.Failed, ErrorCode: ErrStartFailed}
	} else if !rs.isClaimed() {
		s.notStarted(ctx, rs, res)
		return
	}
	unlock := s.lockTask(info.Task.ID)
	defer unlock()
	if res.SessionID != "" && res.SessionID != info.Task.SessionID {
		if err := s.store.SetSession(ctx, info.Task.ID, res.SessionID); err != nil {
			s.logf("scheduler: session of #%d: %v", info.Task.Number, err)
		}
	}
	if len(res.Undelivered) > 0 {
		s.mu.Lock()
		s.undelivered[info.Task.ID] = append(s.undelivered[info.Task.ID], res.Undelivered...)
		s.mu.Unlock()
	}
	if res.Reply != "" {
		s.editRound(info.RoundID, func(m *roundMem) { m.reply = res.Reply })
	}
	if res.Outcome == executor.Failed && info.Task.SessionID != "" && resumeFailed(res.ErrorCode) {
		next, err := s.store.RetryFresh(ctx, rs.id, res.ErrorCode)
		if err == nil {
			s.editRound(info.RoundID, func(m *roundMem) { m.notes = addNote(m.notes, NoteResumeLost) })
			s.startRun(next)
			return
		}
		if !errors.Is(err, task.ErrConflict) {
			s.logf("scheduler: fresh session of #%d: %v", info.Task.Number, err)
		}
	}
	in := task.FinishInput{State: runOutcome(res.Outcome, info.Task.Executor), ErrorCode: res.ErrorCode,
		NeedsOwner: res.NeedsOwner != "", Credits: res.Credits + rs.routeCredits, InputTokens: res.InputTokens, OutputTokens: res.OutputTokens,
		Model: rs.model, Effort: rs.effort, RouteReason: rs.routeReason, RouteTier: rs.routeTier, RouteCredits: rs.routeCredits,
		ContextPct: res.ContextPct, ContextKnown: res.ContextKnown, Handoff: rs.handedOff}
	if res.NeedsOwner != "" {
		// Pause first: FinishRun promotes the next queued round only on an
		// active line, so the queue waits for the owner (R4.3).
		if line, err := s.store.LineOf(ctx, info.Task.BindingID); err == nil && line != 0 {
			if _, err := s.store.PauseLine(ctx, line, string(res.NeedsOwner)); err != nil {
				s.logf("scheduler: pause line %d: %v", line, err)
			}
		}
	}
	f, err := s.store.FinishRun(ctx, rs.id, in)
	if err != nil {
		s.logf("scheduler: finish run %d: %v", rs.id, err)
		return
	}
	switch f.RoundState {
	case task.RoundWaitingApproval, task.RoundRunning:
		if r := strings.TrimSpace(res.Reply); r != "" {
			s.editRound(info.RoundID, func(m *roundMem) { m.earlier = append(m.earlier, r) })
		}
		if f.RoundState == task.RoundRunning {
			s.startRun(f.ContinueRunID) // Kiro: decided before this run ended
		}
		return // Kiro asked; the decision starts the continuation
	}
	reason := string(res.NeedsOwner)
	if f.RoundState != task.RoundNeedsOwner {
		reason = f.RoundReason
	}
	reply := withEarlier(s.editRound(info.RoundID, func(*roundMem) {}).earlier, res.Reply)
	s.roundEnded(ctx, info.Task.ID, f.RoundID, endDetails{reply: reply, test: res.Test, errorCode: in.ErrorCode,
		reason: reason})
	s.startRun(f.Next.RunID)
}

// afterApproval heads the reply of the run that went on after the owner's
// decision, when the result card also shows what came before it.
const afterApproval = "**你确认之后：**"

// withEarlier is a round's reply for its result card: the replies of the
// runs that ended waiting for the owner, then the last run's under
// afterApproval (the last one alone when there were none).
func withEarlier(earlier []string, last string) string {
	if len(earlier) == 0 {
		return last
	}
	parts := append([]string(nil), earlier...)
	if l := strings.TrimSpace(last); l != "" {
		parts = append(parts, afterApproval+"\n\n"+l)
	}
	return strings.Join(parts, "\n\n---\n\n")
}

// notStarted records a run whose executor answered with a Result without
// starting a process. Both executors do so when a check before the start
// fails: with NeedsOwner (design「需要你回到电脑前」: login expired, CLI
// version not verified, hook self-check or config check failed, dependency
// missing) the line pauses and the round ends needs_owner, so its queue
// waits for the owner (R4.3); otherwise (a refused workspace, a
// cancellation before the start) the round ends not_done(failed) with the code.
func (s *Scheduler) notStarted(ctx context.Context, rs *runState, res executor.Result) {
	code := res.ErrorCode
	if code == "" {
		code = ErrStartFailed
	}
	if res.NeedsOwner == "" {
		s.failPending(ctx, rs, code)
		return
	}
	info := rs.info
	unlock := s.lockTask(info.Task.ID)
	defer unlock()
	if line, err := s.store.LineOf(ctx, info.Task.BindingID); err == nil && line != 0 {
		if _, err := s.store.PauseLine(ctx, line, string(res.NeedsOwner)); err != nil {
			s.logf("scheduler: pause line %d: %v", line, err)
		}
	}
	f, err := s.store.OwnerPending(ctx, rs.id, code)
	if errors.Is(err, task.ErrConflict) {
		return // stopped meanwhile: the stop ended the round
	}
	if err != nil {
		s.logf("scheduler: run %d needs the owner: %v", rs.id, err)
		return
	}
	reason := string(res.NeedsOwner)
	if f.RoundState != task.RoundNeedsOwner {
		reason = f.RoundReason
	}
	s.roundEnded(ctx, info.Task.ID, f.RoundID, endDetails{errorCode: code, reason: reason})
	s.startRun(f.Next.RunID)
}

// stopRequested reports whether a stop or timeout is pending on the round:
// then the run is recorded as cancelled or timed_out and nothing is
// committed.
func (s *Scheduler) stopRequested(ctx context.Context, roundID int64) bool {
	r, err := s.store.Round(ctx, roundID)
	return err != nil || r.Reason != ""
}

func runOutcome(o executor.Outcome, exec task.Executor) task.RunState {
	switch o {
	case executor.Succeeded:
		return task.RunSucceeded
	case executor.Cancelled:
		return task.RunCancelled
	case executor.Interrupted:
		return task.RunInterrupted
	case executor.PausedForApproval:
		if exec == task.Kiro {
			return task.RunPausedForApproval
		}
	}
	return task.RunFailed
}
