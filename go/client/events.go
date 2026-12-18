package client

import (
	"log/slog"

	"github.com/Bobsans/DarkWS/go/v5/internal/diagnostics"
)

// Observers never run under the client lock or on the read loop. Drain a
// single FIFO so callbacks may call back into the client, including Close.
func (c *Client) transitionLocked(next State, reason error) {
	if next == c.state {
		return
	}
	change := StateChange{Previous: c.state, State: next, Reason: reason}
	if next == Connected {
		c.metrics.connections.Add(1)
		if c.state == Reconnecting {
			c.metrics.reconnections.Add(1)
		}
	}
	c.state = next
	if fn := c.opts.OnStateChanged; fn != nil || c.opts.Logger != nil {
		c.enqueueLocked(func() {
			diagnostics.Log(c.opts.Logger, slog.LevelDebug, "darkws.client.state", slog.String("previous", string(change.Previous)), slog.String("state", string(change.State)))
			if fn != nil {
				fn(change)
			}
		})
	}
}

func (c *Client) reportLocked(err error) {
	c.metrics.background.Add(1)
	if c.opts.OnError == nil && c.opts.Logger == nil {
		return
	}
	if c.queuedErrors >= c.opts.SubscriptionBuffer {
		c.metrics.dropped.Add(1)
		return
	}
	c.queuedErrors++
	c.enqueueLocked(func() {
		defer func() { c.mu.Lock(); c.queuedErrors--; c.mu.Unlock() }()
		c.logFailure("darkws.client.error", slog.LevelWarn, err)
		if c.opts.OnError != nil {
			c.opts.OnError(err)
		}
	})
}

// Traffic observers must never block the reader or grow an unbounded queue.
func (c *Client) observeLocked(fn func()) {
	if c.queuedObservers >= c.opts.SubscriptionBuffer {
		c.reportLocked(ErrSlowConsumer)
		return
	}
	c.queuedObservers++
	c.enqueueLocked(func() {
		defer func() { c.mu.Lock(); c.queuedObservers--; c.mu.Unlock() }()
		fn()
	})
}

func (c *Client) enqueueLocked(fn func()) {
	c.events = append(c.events, fn)
	if !c.dispatching {
		c.dispatching = true
		go c.dispatchEvents()
	}
}

func (c *Client) dispatchEvents() {
	for {
		c.mu.Lock()
		if len(c.events) == 0 {
			c.events = nil
			c.dispatching = false
			c.mu.Unlock()
			return
		}
		fn := c.events[0]
		c.events[0] = nil
		c.events = c.events[1:]
		c.mu.Unlock()
		func() {
			// An observer failure must not stop subsequent lifecycle notifications.
			defer func() { _ = recover() }()
			fn()
		}()
	}
}
