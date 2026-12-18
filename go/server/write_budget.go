package server

import (
	"context"
	"sync"
	"sync/atomic"
	"time"
)

var writeBudgets = sync.Pool{New: func() any { return new(writeBudget) }}

// Each worker reuses one timer. Each write still owns its context: retaining
// the previous context cannot observe the next recipient or extend a deadline.
type writeBudget struct {
	timer  *time.Timer
	fired  chan struct{}
	active atomic.Pointer[writeContext]
}

type writeContext struct {
	context.Context
	deadline time.Time
	cancel   context.CancelCauseFunc
}

func (c *writeContext) Deadline() (time.Time, bool) { return c.deadline, true }

func (c *writeContext) Err() error {
	err := c.Context.Err()
	if err == context.Canceled && context.Cause(c.Context) == context.DeadlineExceeded {
		return context.DeadlineExceeded
	}
	return err
}

func (w *writeBudget) expire() {
	w.active.Load().cancel(context.DeadlineExceeded)
	w.fired <- struct{}{}
}

func (w *writeBudget) write(c *connection, data []byte, timeout time.Duration) error {
	if c.ws != nil {
		if err := c.lockWriter(c.ctx); err != nil {
			return err
		}
		defer func() { <-c.writer }()
	}
	ctx, cancel := context.WithCancelCause(c.ctx)
	send := &writeContext{Context: ctx, deadline: time.Now().Add(timeout), cancel: cancel}
	w.active.Store(send)
	if w.timer == nil {
		w.fired = make(chan struct{})
		w.timer = time.AfterFunc(timeout, w.expire)
	} else {
		w.timer.Reset(timeout)
	}
	defer w.finish(cancel)
	return c.writeMessage(send, data)
}

func (w *writeBudget) finish(cancel context.CancelCauseFunc) {
	// Stop returning false means the callback owns this write. Join it before
	// changing the active pointer, even if the socket finished simultaneously.
	if !w.timer.Stop() {
		<-w.fired
	}
	w.active.Store(nil)
	cancel(nil)
}
