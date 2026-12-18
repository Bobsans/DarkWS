// Package testing runs DarkWS handlers through the actual Go server pipeline
// without HTTP listeners, WebSockets or Redis. Import it as dwtest alongside
// the standard library's testing package.
package testing

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"sync"
	"sync/atomic"

	"github.com/Bobsans/DarkWS/go/v5/client"
	"github.com/Bobsans/DarkWS/go/v5/internal/payload"
	"github.com/Bobsans/DarkWS/go/v5/server"
)

// Host owns an isolated server. Register normal actions on Server.
type Host struct {
	Server     *server.Server
	local      *server.LocalServer
	next       atomic.Uint64
	mu         sync.Mutex
	broadcasts []server.BroadcastMessage
}

// NewHost creates a fresh host. Pass nil for default server options.
func NewHost(opts *server.Options) *Host {
	h := &Host{}
	h.local = server.NewLocal(opts, func(m server.BroadcastMessage) {
		m.Data = bytes.Clone(m.Data)
		h.mu.Lock()
		h.broadcasts = append(h.broadcasts, m)
		h.mu.Unlock()
	})
	h.Server = h.local.Server()
	return h
}

// Close cancels active calls and releases the host. Captures remain readable.
func (h *Host) Close() error { return h.Server.Close() }

// Broadcasts returns independent snapshots, including publications with no recipients.
func (h *Host) Broadcasts() []server.BroadcastMessage {
	h.mu.Lock()
	defer h.mu.Unlock()
	result := make([]server.BroadcastMessage, len(h.broadcasts))
	for i, m := range h.broadcasts {
		m.Data = bytes.Clone(m.Data)
		result[i] = m
	}
	return result
}

// Connection captures responses and broadcasts in delivery order.
type Connection struct {
	host     *Host
	local    *server.LocalConnection
	mu       sync.Mutex
	messages []json.RawMessage
}

// CreateConnection registers an anonymous or authenticated recipient with an
// optional HTTP upgrade request. The session is supplied by the test.
func (h *Host) CreateConnection(session *server.Session, upgrade ...*http.Request) (*Connection, error) {
	if len(upgrade) > 1 {
		return nil, errors.New("darkws: expected at most one upgrade request")
	}
	var req *http.Request
	if len(upgrade) == 1 {
		req = upgrade[0]
	}
	c := &Connection{host: h}
	local, err := h.local.Open(session, req, func(ctx context.Context, data []byte) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		c.messages = append(c.messages, bytes.Clone(data))
		c.mu.Unlock()
		return nil
	})
	if err != nil {
		return nil, err
	}
	c.local = local
	return c, nil
}

func (c *Connection) ID() string   { return c.local.ID() }
func (c *Connection) IsOpen() bool { return c.local.IsOpen() }
func (c *Connection) Close() error { return c.local.Close() }

// SentMessages returns a deep copy of all messages, including broadcasts.
func (c *Connection) SentMessages() []json.RawMessage {
	c.mu.Lock()
	defer c.mu.Unlock()
	result := make([]json.RawMessage, len(c.messages))
	for i, msg := range c.messages {
		result[i] = bytes.Clone(msg)
	}
	return result
}

func (h *Host) check(c *Connection) error {
	if c == nil || c.host != h {
		return errors.New("darkws: connection belongs to another test host")
	}
	if !c.IsOpen() {
		return http.ErrServerClosed
	}
	return nil
}

// CreateScope provides the context for calling a handler directly. Release it
// after the call. Use Request to include authorization, binding and filters.
func (h *Host) CreateScope(ctx context.Context, c *Connection) (context.Context, context.CancelFunc, error) {
	if err := h.check(c); err != nil {
		return nil, nil, err
	}
	scoped, release := c.local.Scope(ctx)
	return scoped, release, nil
}

// Response is a server reply. Missing Data is nil, explicit null is JSON null.
type Response struct {
	ID    string          `json:"id"`
	Error string          `json:"error,omitempty"`
	Data  json.RawMessage `json:"data,omitempty"`
}

// Invoke sends a request with an explicit ID, including reserved IDs for tests.
// Server rejections are represented in Response. Go errors indicate local failures.
func (h *Host) Invoke(ctx context.Context, c *Connection, id, action string, args ...any) (Response, error) {
	if err := h.check(c); err != nil {
		return Response{}, err
	}
	if err := ctx.Err(); err != nil {
		return Response{}, err
	}
	if len(args) > 1 {
		return Response{}, errors.New("darkws: expected at most one payload")
	}
	request := map[string]any{"id": id, "action": action}
	if len(args) == 1 {
		request["data"] = args[0]
	}
	wire, err := json.Marshal(request)
	if err != nil {
		return Response{}, err
	}
	reply, err := c.local.Invoke(ctx, wire)
	if err != nil {
		return Response{}, err
	}
	var response Response
	err = json.Unmarshal(reply, &response)
	return response, err
}

// Request assigns a unique ID and returns the matching response directly.
func (h *Host) Request(ctx context.Context, c *Connection, action string, args ...any) (Response, error) {
	return h.Invoke(ctx, c, strconv.FormatUint(h.next.Add(1), 10), action, args...)
}

// Request decodes a typed result and exposes the same response errors as the client.
func Request[T any](ctx context.Context, c *Connection, action string, args ...any) (T, error) {
	var value T
	if c == nil || c.host == nil {
		return value, errors.New("darkws: missing test connection")
	}
	response, err := c.host.Request(ctx, c, action, args...)
	if err != nil {
		return value, err
	}
	if response.Error != "" {
		return value, &client.ResponseError{Code: response.Error, Data: response.Data, RequestID: response.ID, Action: action}
	}
	if response.Data == nil {
		return value, client.ErrNoData
	}
	err = payload.Decode(response.Data, &value)
	return value, err
}
