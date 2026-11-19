package pgsession

import (
	"context"
	"sync"
)

// CommandSlot holds the cancel function of the command in flight. Its zero value
// is ready to use. Its mutex is a leaf: no work runs under it except context
// cancellation. The server mutex may be held before acquiring the slot mutex.
// Begin and its returned done function belong to one serial owner; done must run
// exactly once before the next Begin. Cancel may run concurrently with them.
type CommandSlot struct {
	mu     sync.Mutex
	cancel context.CancelCauseFunc
}

// Begin registers a new command derived from parent and returns its completion
// function, which clears the slot and cancels the command context.
func (c *CommandSlot) Begin(parent context.Context) (context.Context, func()) {
	ctx, cancel := context.WithCancelCause(parent)
	c.mu.Lock()
	c.cancel = cancel
	c.mu.Unlock()
	return ctx, func() {
		c.mu.Lock()
		c.cancel = nil
		c.mu.Unlock()
		cancel(nil)
	}
}

// Cancel cancels the registered command with cause, returning false if none is
// in flight.
func (c *CommandSlot) Cancel(cause error) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.cancel == nil {
		return false
	}
	c.cancel(cause)
	return true
}
