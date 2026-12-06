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

// Executor is a fake executor that records requests. By default it reports
// Started and one step, then succeeds with its ID and the prompt as the
// conclusion. Set Script to drive steps, judgements, pauses or blocking.
type Executor struct {
	id executor.ID
	// Script, when set, runs after Started instead of the default
	// behaviour.
	Script func(ctx context.Context, req executor.Request, cb executor.Callbacks) (executor.Result, error)

	mu    sync.Mutex
	Calls []executor.Request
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
	cb.OnStep(executor.Step{Text: "reading"})
	session := req.SessionID
	if session == "" {
		session = fmt.Sprintf("%s-session-%d", e.id, req.Task)
	}
	if ctx.Err() != nil {
		return executor.Result{Outcome: executor.Cancelled, SessionID: session}, nil
	}
	return executor.Result{Outcome: executor.Succeeded, Conclusion: string(e.id) + ": " + req.Prompt, SessionID: session}, nil
}

// Requests returns a copy of the recorded requests.
func (e *Executor) Requests() []executor.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]executor.Request(nil), e.Calls...)
}
