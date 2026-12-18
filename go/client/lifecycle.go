package client

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"

	"github.com/coder/websocket"
)

// State describes a logical client. Connected means session restoration completed.
type State string

const (
	Disconnected State = "disconnected"
	Connecting   State = "connecting"
	Connected    State = "connected"
	Reconnecting State = "reconnecting"
	Closed       State = "closed"
)

// StateChange is an ordered transition. Reason is set on background failures.
type StateChange struct {
	Previous State
	State    State
	Reason   error
}

// A cycle owns one initial dial and all automatic reconnects until it stops.
// Keeping waiters tied to their cycle prevents them crossing a manual stop.
type cycle struct {
	ctx             context.Context
	stop            context.CancelCauseFunc
	active          *connection
	changed         chan struct{}
	wake            context.CancelCauseFunc
	expedite        bool
	restoreFailures uint64
}

func newCycle() *cycle {
	ctx, stop := context.WithCancelCause(context.Background())
	return &cycle{ctx: ctx, stop: stop, changed: make(chan struct{})}
}

// State returns a snapshot, including transitions in progress.
func (c *Client) State() State {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.state
}

// Done closes when this connection cycle ends. A new explicit Connect or
// Reconnect after a stop creates a fresh channel. Automatic retries keep it.
func (c *Client) Done() <-chan struct{} {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.cycle.ctx.Done()
}

// Err reports why the current cycle ended, or nil while it is live.
func (c *Client) Err() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == Closed {
		return ErrClosed
	}
	return context.Cause(c.cycle.ctx)
}

// Connect joins the current attempt or starts a stopped client. Canceling ctx
// stops only this wait. Close the client when it is no longer needed.
func (c *Client) Connect(ctx context.Context) error { return c.connect(ctx, false) }

// Reconnect skips backoff or replaces an opening attempt. A ready connection
// stays open. Use Disconnect followed by Connect to replace a healthy socket.
func (c *Client) Reconnect(ctx context.Context) error { return c.connect(ctx, true) }

var errRestart = errors.New("darkws: superseded connection attempt")

func (c *Client) connect(ctx context.Context, restart bool) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	c.mu.Lock()
	if c.state == Closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if c.cycle.ctx.Err() != nil {
		c.cycle = newCycle()
	}
	cy := c.cycle
	if cy.active != nil && cy.active.ctx.Err() != nil {
		// A caller can see the transport error just before run detaches it.
		cy.expedite = true
	} else if restart && cy.wake != nil {
		cy.wake(errRestart)
	} else if restart && c.state == Reconnecting {
		cy.expedite = true
	}
	c.mu.Unlock()
	wait, cancel := withTimeout(ctx, c.opts.ConnectTimeout, TimeoutConnection)
	defer cancel()
	_, err := c.wait(wait, cy)
	return err
}

func (c *Client) wait(ctx context.Context, cy *cycle) (*connection, error) {
	c.mu.Lock()
	failures := cy.restoreFailures
	c.mu.Unlock()
	for {
		if err := context.Cause(ctx); err != nil {
			return nil, err
		}
		c.mu.Lock()
		if err := context.Cause(cy.ctx); err != nil {
			c.mu.Unlock()
			return nil, err
		}
		if failures != cy.restoreFailures {
			c.mu.Unlock()
			return nil, ErrAuthentication
		}
		if c.state == Disconnected {
			c.transitionLocked(Connecting, nil)
			// Preserve the initiating caller's values for the first handshake,
			// without letting its deadline cancel other connection waiters.
			go c.run(cy, context.WithoutCancel(ctx))
		}
		active, changed := cy.active, cy.changed
		c.mu.Unlock()
		if active != nil && active.ctx.Err() == nil {
			return active, nil
		}
		select {
		case <-ctx.Done():
			return nil, context.Cause(ctx)
		case <-cy.ctx.Done():
			return nil, context.Cause(cy.ctx)
		case <-changed:
		}
	}
}

// Only run installs a ready socket. An interrupted attempt is discarded even
// when its transport happened to finish the handshake at the same instant.
func (c *Client) run(cy *cycle, first context.Context) {
	var delay time.Duration
	for {
		c.mu.Lock()
		if cy.ctx.Err() != nil {
			c.mu.Unlock()
			return
		}
		if cy.expedite {
			delay = 0
			cy.expedite = false
		}
		parent := cy.ctx
		if first != nil {
			parent, first = first, nil
		}
		attempt, wake := context.WithCancelCause(parent)
		cy.wake = wake
		c.mu.Unlock()
		if delay > 0 {
			select {
			case <-attempt.Done():
			case <-time.After(delay/2 + rand.N(delay/2+1)):
			}
		}
		var conn *connection
		var err error
		if attempt.Err() == nil {
			conn, err = c.open(attempt, cy)
		}
		c.mu.Lock()
		restarted := context.Cause(attempt) == errRestart
		cy.wake = nil
		wake(nil)
		if cy.ctx.Err() != nil || restarted {
			c.mu.Unlock()
			if conn != nil {
				conn.fail(ErrDisconnected)
			}
			if cy.ctx.Err() != nil {
				return
			}
			delay = 0
			continue
		}
		if err == nil {
			err = context.Cause(conn.ctx)
		}
		if err != nil {
			if c.opts.DisableReconnect || permanentFailure(err) {
				c.stopLocked(cy, err)
				c.mu.Unlock()
				return
			}
			c.transitionLocked(Reconnecting, err)
			c.reportLocked(err)
			c.mu.Unlock()
			if delay == 0 {
				delay = min(c.opts.ReconnectDelay, 30*time.Second)
			} else {
				delay = min(delay, 15*time.Second) * 2
			}
			continue
		}

		if conn.restoreError != nil {
			cy.restoreFailures++
			c.reportLocked(conn.restoreError)
		}
		cy.active = conn
		c.transitionLocked(Connected, nil)
		close(cy.changed)
		cy.changed = make(chan struct{})
		c.mu.Unlock()
		if !c.opts.DisableHeartbeat {
			go conn.heartbeat()
		}
		<-conn.ctx.Done()
		c.mu.Lock()
		if cy.ctx.Err() != nil {
			c.mu.Unlock()
			return
		}
		cy.active = nil
		close(cy.changed)
		cy.changed = make(chan struct{})
		cause := context.Cause(conn.ctx)
		if !cy.expedite && (c.opts.DisableReconnect || errors.Is(cause, ErrProtocol)) {
			c.stopLocked(cy, cause)
			c.mu.Unlock()
			return
		}
		c.transitionLocked(Reconnecting, cause)
		c.reportLocked(cause)
		delay = min(c.opts.ReconnectDelay, 30*time.Second)
		c.mu.Unlock()
	}
}

func (c *Client) stopLocked(cy *cycle, err error) {
	if permanentFailure(err) {
		c.endRequestsLocked()
	}
	cy.stop(err)
	c.transitionLocked(Disconnected, err)
	c.reportLocked(err)
}

func permanentFailure(err error) bool {
	return errors.Is(err, ErrAuthentication) || errors.Is(err, ErrProtocol) || errors.Is(err, ErrConfiguration)
}

// Explicit stops and permanent failures invalidate all outstanding retries,
// even if another caller immediately starts a new cycle.
func (c *Client) endRequestsLocked() {
	close(c.requestBoundary)
	c.requestBoundary = make(chan struct{})
}

// Disconnect stops recovery and pending calls. Subscriptions remain registered.
// Only an explicit Connect or Reconnect starts another cycle.
func (c *Client) Disconnect(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return c.shutdown(ctx, false)
}

// Close permanently stops the client and releases all subscriptions.
func (c *Client) Close() error { return c.shutdown(context.Background(), true) }

func (c *Client) shutdown(ctx context.Context, final bool) error {
	c.mu.Lock()
	if c.state == Closed {
		c.mu.Unlock()
		if final {
			return nil
		}
		return ErrClosed
	}
	cy := c.cycle
	conn := cy.active
	c.endRequestsLocked()
	cy.active = nil
	if final {
		cy.stop(ErrClosed)
		c.transitionLocked(Closed, nil)
		for sub := range c.subscriptions {
			sub.closeLocked(ErrClosed)
		}
	} else {
		cy.stop(ErrDisconnected)
		c.transitionLocked(Disconnected, nil)
	}
	if cy.wake != nil {
		cy.wake(context.Cause(cy.ctx))
	}
	c.mu.Unlock()
	if conn == nil {
		return nil
	}
	// The transport performs a bounded handshake of its own. A shorter caller
	// deadline limits the wait without transferring ownership back to the client.
	closeCtx, cancel := withTimeout(ctx, c.opts.CloseTimeout, TimeoutClose)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- conn.ws.Close(websocket.StatusNormalClosure, "") }()
	select {
	case err := <-done:
		if err != nil {
			return transportError(err)
		}
		return nil
	case <-closeCtx.Done():
		return context.Cause(closeCtx)
	}
}
