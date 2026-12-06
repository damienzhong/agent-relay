// Package executortest provides an in-memory executor for tests.
package executortest

import (
	"context"
	"fmt"
	"sync"
	"time"

	"agentrelay/internal/executor"
)

// FakePID is the PID the fake reports through Callbacks.Started. It is
// above the macOS PID limit, so signalling it can never hit a real process.
const FakePID = 1 << 30

// Executor is a fake executor that records requests and the judgements it
// gets. Run reports Started, then runs Script when it is set and plays
// Plan otherwise.
type Executor struct {
	id executor.ID
	// Plan is played when Script is nil. The zero Plan reports one output
	// and the step "reading", then succeeds with "<id>: <prompt>" as the
	// reply.
	Plan Plan
	// Script, when set, runs after Started instead of Plan.
	Script func(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error)

	mu     sync.Mutex
	Calls  []executor.Request
	judged []executor.Judgement
}

// Plan is a scripted run, played in this order: Err, Steps, Actions,
// Block, Result.
type Plan struct {
	// Err is returned right after Started: no work was done.
	Err error
	// Steps are reported in order, each after one Output. Nil means the
	// single step "reading"; an empty slice means none.
	Steps []string
	// Actions are judged one after the other. Accept and Decline go on to
	// the next action. A Paused judgement ends the run as PausedForApproval,
	// as Kiro does; Cancel ends it as Cancelled.
	Actions []executor.ActionRequest
	// Block waits for ctx to be cancelled, then the run ends as Cancelled.
	Block bool
	// Result is what the run returns at the end. A zero Outcome means
	// Succeeded, an empty Reply "<id>: <prompt>", an empty SessionID the
	// request's session or "<id>-session-<task>".
	Result executor.Result
}

func New(id executor.ID) *Executor {
	return &Executor{id: id}
}

func (e *Executor) ID() executor.ID { return e.id }

func (e *Executor) Run(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	e.mu.Lock()
	e.Calls = append(e.Calls, req)
	e.mu.Unlock()
	if err := cb.OnStarted(FakePID, time.Now()); err != nil {
		return executor.Result{}, err
	}
	if e.Script != nil {
		return e.Script(ctx, req, cb)
	}
	return e.play(ctx, req, cb)
}

func (e *Executor) play(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error) {
	p := e.Plan
	if p.Err != nil {
		return executor.Result{}, p.Err
	}
	res := p.Result
	if res.SessionID == "" {
		res.SessionID = req.SessionID
	}
	if res.SessionID == "" {
		res.SessionID = fmt.Sprintf("%s-session-%d", e.id, req.Task)
	}
	steps := p.Steps
	if steps == nil {
		steps = []string{"reading"}
	}
	for _, s := range steps {
		cb.OnOutput()
		cb.OnStep(executor.Step{Text: s})
	}
	for _, a := range p.Actions {
		if ctx.Err() != nil {
			break
		}
		j := cb.OnJudge(ctx, a)
		e.mu.Lock()
		e.judged = append(e.judged, j)
		e.mu.Unlock()
		switch {
		case j.Verdict == executor.Cancel:
			return executor.Result{Outcome: executor.Cancelled, SessionID: res.SessionID}, nil
		case j.Paused:
			return executor.Result{Outcome: executor.PausedForApproval, SessionID: res.SessionID}, nil
		}
	}
	if p.Block {
		<-ctx.Done()
	}
	if ctx.Err() != nil {
		return executor.Result{Outcome: executor.Cancelled, SessionID: res.SessionID}, nil
	}
	if res.Outcome == "" {
		res.Outcome = executor.Succeeded
	}
	if res.Reply == "" {
		res.Reply = string(e.id) + ": " + req.Prompt
	}
	return res, nil
}

// Requests returns a copy of the recorded requests.
func (e *Executor) Requests() []executor.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]executor.Request(nil), e.Calls...)
}

// Judged returns the judgements Plan's actions got, in order.
func (e *Executor) Judged() []executor.Judgement {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]executor.Judgement(nil), e.judged...)
}
