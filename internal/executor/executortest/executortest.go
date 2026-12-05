// Package executortest provides an in-memory executor for tests.
package executortest

import (
	"context"
	"sync"

	"agentrelay/internal/executor"
)

// Executor is a fake executor that records requests and returns a fixed
// summary prefixed with its ID.
type Executor struct {
	id executor.ID

	mu    sync.Mutex
	Calls []executor.Request
}

func New(id executor.ID) *Executor {
	return &Executor{id: id}
}

func (e *Executor) ID() executor.ID { return e.id }

func (e *Executor) Run(ctx context.Context, req executor.Request, progress func(executor.Progress)) (executor.Result, error) {
	e.mu.Lock()
	e.Calls = append(e.Calls, req)
	e.mu.Unlock()
	progress(executor.Progress{Text: "reading"})
	if ctx.Err() != nil {
		return executor.Result{Outcome: executor.Cancelled}, nil
	}
	return executor.Result{Outcome: executor.Succeeded, Summary: string(e.id) + ": " + req.Prompt}, nil
}

// Requests returns a copy of the recorded requests.
func (e *Executor) Requests() []executor.Request {
	e.mu.Lock()
	defer e.mu.Unlock()
	return append([]executor.Request(nil), e.Calls...)
}
