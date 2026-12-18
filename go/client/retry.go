package client

import (
	"context"
	"errors"
	"math/rand/v2"
	"time"
)

// NoTimeout disables a request, control, send or pong deadline.
// The caller's context still bounds its own wait.
const NoTimeout time.Duration = -1

// RequestOptions applies to one call or supplies defaults for an action.
// Counts are additional attempts, not the total number of sends. Zero fields
// inherit the action policy. DisableRetries explicitly clears both budgets.
type RequestOptions struct {
	Timeout                 time.Duration
	ConnectionClosedRetries int
	TimeoutRetries          int
	RetryJitter             time.Duration
	DisableRetries          bool
}

func (c *Client) policy(action string, call RequestOptions) (RequestOptions, error) {
	var p RequestOptions
	if defaults := c.opts.RequestOptions; defaults != nil {
		p = defaults(action)
	}
	if call.Timeout != 0 {
		p.Timeout = call.Timeout
	}
	if p.Timeout == 0 {
		p.Timeout = c.opts.RequestTimeout
	}
	if call.ConnectionClosedRetries != 0 {
		p.ConnectionClosedRetries = call.ConnectionClosedRetries
	}
	if call.TimeoutRetries != 0 {
		p.TimeoutRetries = call.TimeoutRetries
	}
	if call.RetryJitter != 0 {
		p.RetryJitter = call.RetryJitter
	}
	if p.Timeout < 0 && p.Timeout != NoTimeout || p.ConnectionClosedRetries < 0 || p.TimeoutRetries < 0 || p.RetryJitter < 0 {
		return RequestOptions{}, errors.New("darkws: invalid request timeout or retry policy")
	}
	if call.DisableRetries || p.DisableRetries {
		p.ConnectionClosedRetries, p.TimeoutRetries = 0, 0
	}
	return p, nil
}

func (p *RequestOptions) retry(err error) bool {
	var timeout *TimeoutError
	if errors.As(err, &timeout) {
		switch timeout.Stage {
		case TimeoutResponse:
			if p.TimeoutRetries == 0 {
				return false
			}
			p.TimeoutRetries--
			return true
		case TimeoutConnection, TimeoutPong:
		default:
			return false
		}
	} else if !errors.Is(err, ErrDisconnected) {
		return false
	}
	if p.ConnectionClosedRetries == 0 {
		return false
	}
	p.ConnectionClosedRetries--
	return true
}

// A transport loss may stop a cycle when automatic reconnect is disabled.
// An explicit retry may restart it, but never cross a user stop or auth failure.
func (c *Client) retryCycle(ctx context.Context, previous *cycle, boundary <-chan struct{}, jitter time.Duration) (*cycle, error) {
	if jitter > 0 {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-boundary:
		case <-time.After(rand.N(jitter)):
		}
	}
	for {
		c.mu.Lock()
		cy := c.cycle
		switch {
		case ctx.Err() != nil:
			c.mu.Unlock()
			return nil, ctx.Err()
		case c.state == Closed:
			c.mu.Unlock()
			return nil, ErrClosed
		case boundary != c.requestBoundary:
			c.mu.Unlock()
			if err := context.Cause(cy.ctx); err != nil {
				return nil, err
			}
			return nil, ErrDisconnected
		case cy.active != nil && cy.active.ctx.Err() != nil:
			// A write can fail before the connection loop detaches the old socket.
			changed := cy.changed
			c.mu.Unlock()
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-boundary:
			case <-changed:
			}
			continue
		case cy.ctx.Err() != nil:
			cy = newCycle()
			c.cycle = cy
		case cy == previous && c.state == Connecting && cy.wake != nil:
			// The readiness deadline may expire just before the initial dial
			// reports its own timeout. Replace it without losing other waiters.
			cy.wake(errRestart)
		}
		c.mu.Unlock()
		return cy, nil
	}
}
