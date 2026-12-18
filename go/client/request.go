package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/payload"
)

// ResponseError carries the server's error code and optional JSON details.
type ResponseError struct {
	Code      string
	Data      json.RawMessage
	RequestID string
	Action    string
}

func (e *ResponseError) Error() string { return e.Code }

// Call returns raw JSON, including literal null, or nil if data was omitted.
// Omit the argument to omit request data. Pass nil to send an explicit null.
func (c *Client) Call(ctx context.Context, action string, args ...any) (json.RawMessage, error) {
	return c.CallWithOptions(ctx, action, RequestOptions{}, args...)
}

// CallWithOptions overrides defaults for one logical call, including all attempts.
// Only opt into retries for idempotent actions.
func (c *Client) CallWithOptions(ctx context.Context, action string, options RequestOptions, args ...any) (data json.RawMessage, callErr error) {
	if err := validateRequest(action, args); err != nil {
		return nil, err
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	cy, boundary := c.cycle, c.requestBoundary
	err := context.Cause(cy.ctx)
	if c.state == Closed {
		err = ErrClosed
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return nil, ErrBusy
	}
	c.metrics.requests.Add(1)
	defer func() {
		if callErr != nil {
			c.metrics.failed.Add(1)
		}
	}()
	policy, err := c.policy(action, options)
	if err != nil {
		return nil, err
	}
	// Serialize application data exactly once. A serializer error must never
	// be mistaken for a transport failure or trigger another attempt.
	req, err := makeRequest(action, args)
	if err != nil {
		return nil, err
	}
	sent := false
	defer func() {
		if sent && errors.Is(callErr, ErrDisconnected) {
			var conn *ConnectionError
			if errors.As(callErr, &conn) {
				copy := *conn
				copy.Sent = true
				callErr = &copy
			} else {
				callErr = &ConnectionError{Sent: true, cause: callErr}
			}
		}
	}()
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		id, data, err := c.encodeRequest(req)
		if err != nil {
			return nil, err
		}
		var result json.RawMessage
		conn, err := c.ready(ctx, cy)
		if err == nil {
			result, err = conn.exchange(ctx, action, id, data, policy.Timeout, &sent)
		}
		if te, ok := err.(*TimeoutError); ok && te.Stage == TimeoutResponse {
			c.metrics.timeouts.Add(1)
		}
		if err == nil || ctx.Err() != nil || !policy.retry(err) {
			if err != nil && ctx.Err() == nil {
				c.logFailure("darkws.client.request_failed", slog.LevelDebug, err)
			}
			return result, err
		}
		c.logFailure("darkws.client.retry", slog.LevelDebug, err)
		cy, err = c.retryCycle(ctx, cy, boundary, policy.RetryJitter)
		if err != nil {
			return nil, err
		}
		c.metrics.retries.Add(1)
	}
}

func (c *Client) ready(ctx context.Context, cy *cycle) (*connection, error) {
	connect, stop := withTimeout(ctx, c.opts.ConnectTimeout, TimeoutConnection)
	defer stop()
	return c.wait(connect, cy)
}

type request struct {
	ID     string          `json:"id"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data,omitempty"`
}

func validateRequest(action string, args []any) error {
	if !validAction(action) {
		return errAction
	}
	if len(args) > 1 {
		return errors.New("darkws: expected at most one payload")
	}
	return nil
}

func makeRequest(action string, args []any) (request, error) {
	req := request{Action: action}
	if len(args) == 1 {
		data, err := json.Marshal(args[0])
		if err != nil {
			return request{}, err
		}
		req.Data = data
	}
	return req, nil
}

func (c *Client) encodeRequest(req request) (string, []byte, error) {
	req.ID = strconv.FormatUint(c.next.Add(1), 10)
	data, err := json.Marshal(req)
	return req.ID, data, err
}

func (s *connection) exchange(parent context.Context, action, id string, data []byte, timeout time.Duration, sent *bool) (json.RawMessage, error) {
	ch := make(chan reply, 1)
	s.mu.Lock()
	s.pending[id] = ch
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.pending, id)
		s.mu.Unlock()
	}()
	if err := s.writeFrame(parent, data, nil, false, sent); err != nil {
		return nil, err
	}
	ctx := parent
	if timeout != NoTimeout {
		var cancel context.CancelFunc
		ctx, cancel = withTimeout(parent, timeout, TimeoutResponse)
		defer cancel()
	}
	var r reply
	select {
	case r = <-ch:
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	case <-s.ctx.Done():
		// A peer can close immediately after a complete response.
		select {
		case r = <-ch:
		default:
			return nil, context.Cause(s.ctx)
		}
	}
	if e, ok := r.err.(*ResponseError); ok {
		e.RequestID = id
		e.Action = action
	}
	return r.data, r.err
}

// Request decodes a required result. Use Call for actions that return no data.
func Request[T any](ctx context.Context, c *Client, action string, args ...any) (T, error) {
	return RequestWithOptions[T](ctx, c, action, RequestOptions{}, args...)
}

// RequestWithOptions decodes the final reply after any explicitly enabled retries.
func RequestWithOptions[T any](ctx context.Context, c *Client, action string, options RequestOptions, args ...any) (T, error) {
	var value T
	data, err := c.CallWithOptions(ctx, action, options, args...)
	if err != nil {
		return value, err
	}
	if data == nil {
		return value, ErrNoData
	}
	if err = payload.Decode(data, &value); err != nil {
		return value, fmt.Errorf("darkws: decode response: %w", err)
	}
	return value, nil
}

// Authenticate replaces the current session. The client never saves this token.
func (c *Client) Authenticate(ctx context.Context, token string) error {
	return c.control(ctx, "auth:", token)
}

// Logout clears the current session and suppresses automatic authentication.
func (c *Client) Logout(ctx context.Context) error {
	return c.control(ctx, "logout", "")
}

func (c *Client) control(parent context.Context, kind, token string) error {
	if err := parent.Err(); err != nil {
		return err
	}
	select {
	case c.slots <- struct{}{}:
		defer func() { <-c.slots }()
	default:
		return ErrBusy
	}
	// Commit logout before any wait. A lost acknowledgement must not cause
	// an automatic login, and an older login cannot undo a later logout.
	c.mu.Lock()
	if c.state == Closed {
		c.mu.Unlock()
		return ErrClosed
	}
	if err := context.Cause(c.cycle.ctx); err != nil {
		c.mu.Unlock()
		return err
	}
	if kind == "logout" {
		c.loggedOut = true
		c.authVersion++
	}
	version := c.authVersion
	cy := c.cycle
	c.mu.Unlock()
	s, err := c.ready(parent, cy)
	if err != nil {
		return err
	}
	return s.command(parent, kind, token, version)
}
