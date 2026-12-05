// Package core joins channel adapters and executors according to local
// configuration. Neither side knows about the other.
package core

import (
	"context"
	"fmt"
	"sync"

	"agentrelay/internal/executor"
	"agentrelay/internal/im"
)

// Dispatcher routes each channel's messages to the executor configured for it.
type Dispatcher struct {
	channels  *im.Registry
	executors *executor.Registry
	workdir   string

	mu     sync.RWMutex
	routes map[im.ID]executor.ID
}

func NewDispatcher(channels *im.Registry, executors *executor.Registry, workdir string) *Dispatcher {
	return &Dispatcher{channels: channels, executors: executors, workdir: workdir, routes: map[im.ID]executor.ID{}}
}

// SetRoute selects the executor for a channel. Both must be registered.
func (d *Dispatcher) SetRoute(ch im.ID, ex executor.ID) error {
	if _, ok := d.channels.Get(ch); !ok {
		return fmt.Errorf("core: unknown channel %q", ch)
	}
	if _, ok := d.executors.Get(ex); !ok {
		return fmt.Errorf("core: unknown executor %q", ex)
	}
	d.mu.Lock()
	d.routes[ch] = ex
	d.mu.Unlock()
	return nil
}

// Handle runs msg on the executor routed for its channel and reports progress
// and the result on one card in the source channel.
func (d *Dispatcher) Handle(ctx context.Context, taskID string, msg im.DirectMessage) error {
	d.mu.RLock()
	exID, ok := d.routes[msg.Channel]
	d.mu.RUnlock()
	if !ok {
		return fmt.Errorf("core: no executor routed for channel %q", msg.Channel)
	}
	ch, ok := d.channels.Get(msg.Channel)
	if !ok {
		return fmt.Errorf("core: unknown channel %q", msg.Channel)
	}
	ex, ok := d.executors.Get(exID)
	if !ok {
		return fmt.Errorf("core: unknown executor %q", exID)
	}

	ref, err := ch.SendCard(ctx, msg.ChatID, im.Card{TaskID: taskID, State: im.CardQueued})
	if err != nil {
		return fmt.Errorf("core: send card: %w", err)
	}
	if err := ch.UpdateCard(ctx, ref, im.Card{TaskID: taskID, State: im.CardRunning}); err != nil {
		return fmt.Errorf("core: update card: %w", err)
	}
	res, runErr := ex.Run(ctx, executor.Request{TaskID: taskID, Workdir: d.workdir, Prompt: msg.Text}, func(executor.Progress) {})
	final := im.Card{TaskID: taskID, State: cardState(res.Outcome, runErr), Summary: res.Summary}
	if err := ch.UpdateCard(context.WithoutCancel(ctx), ref, final); err != nil {
		return fmt.Errorf("core: update card: %w", err)
	}
	return runErr
}

func cardState(o executor.Outcome, err error) im.CardState {
	if err != nil {
		return im.CardFailed
	}
	switch o {
	case executor.Succeeded:
		return im.CardSucceeded
	case executor.Cancelled:
		return im.CardCancelled
	default:
		return im.CardFailed
	}
}
