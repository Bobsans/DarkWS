package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"unicode/utf8"
)

// Send writes one JSON value without registering a pending request or retry.
// Use SendAction to generate a DarkWS request ID and SendText for unquoted text.
func (c *Client) Send(ctx context.Context, value any) error {
	cy, err := c.sendCycle(ctx)
	if err != nil {
		return err
	}
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return c.sendOnce(ctx, cy, data)
}

// SendText writes a UTF-8 text message. Use Authenticate and Logout for session
// commands so that their uncorrelated acknowledgements cannot overlap.
func (c *Client) SendText(ctx context.Context, text string) error {
	if !utf8.ValidString(text) || strings.HasPrefix(text, "auth:") || text == "logout" {
		return errors.New("darkws: expected UTF-8 text other than a session command")
	}
	cy, err := c.sendCycle(ctx)
	if err != nil {
		return err
	}
	return c.sendOnce(ctx, cy, []byte(text))
}

// SendAction sends a regular DarkWS request and ignores its response, including
// application errors. Successful return confirms only the local socket write.
func (c *Client) SendAction(ctx context.Context, action string, args ...any) error {
	if err := validateRequest(action, args); err != nil {
		return err
	}
	cy, err := c.sendCycle(ctx)
	if err != nil {
		return err
	}
	req, err := makeRequest(action, args)
	if err != nil {
		return err
	}
	_, data, err := c.encodeRequest(req)
	if err != nil {
		return err
	}
	return c.sendOnce(ctx, cy, data)
}

func (c *Client) sendCycle(ctx context.Context) (*cycle, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == Closed {
		return nil, ErrClosed
	}
	return c.cycle, context.Cause(c.cycle.ctx)
}

func (c *Client) sendOnce(ctx context.Context, cy *cycle, data []byte) error {
	conn, err := c.ready(ctx, cy)
	if err != nil {
		return err
	}
	return conn.write(ctx, data, nil)
}
