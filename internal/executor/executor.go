// Package executor defines the execution side of AgentRelay: official coding
// assistant CLIs run as restricted read-only executors. Executors never handle
// IM events or cards.
package executor

import (
	"context"
	"fmt"
	"sort"
	"sync"
)

// ID identifies an executor, for example "kiro" or "codex".
type ID string

// Request is one read-only task. Prompt is data for the executor protocol or
// stdin, never a command line argument.
type Request struct {
	TaskID  string
	Workdir string // AgentRelay-controlled read-only view
	Prompt  string
}

// Progress is a redacted progress update.
type Progress struct {
	Text string
}

// Outcome is the terminal state of a run.
type Outcome string

const (
	Succeeded Outcome = "succeeded"
	Failed    Outcome = "failed"
	Cancelled Outcome = "cancelled"
)

// Result is reported only after the executor process has actually stopped.
type Result struct {
	Outcome Outcome
	Summary string
}

// Executor is implemented by every coding assistant CLI adapter.
type Executor interface {
	ID() ID
	// Run executes req and returns after the underlying process has exited.
	// Cancelling ctx requests cancellation; Run still waits for the process.
	Run(ctx context.Context, req Request, progress func(Progress)) (Result, error)
}

// Registry holds the executors registered at startup.
type Registry struct {
	mu        sync.RWMutex
	executors map[ID]Executor
}

func NewRegistry() *Registry {
	return &Registry{executors: map[ID]Executor{}}
}

func (r *Registry) Register(e Executor) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.executors[e.ID()]; ok {
		return fmt.Errorf("executor: %q already registered", e.ID())
	}
	r.executors[e.ID()] = e
	return nil
}

func (r *Registry) Get(id ID) (Executor, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	e, ok := r.executors[id]
	return e, ok
}

func (r *Registry) IDs() []ID {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]ID, 0, len(r.executors))
	for id := range r.executors {
		ids = append(ids, id)
	}
	sort.Slice(ids, func(i, j int) bool { return ids[i] < ids[j] })
	return ids
}
