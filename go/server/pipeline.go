package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"reflect"
	"sync/atomic"
)

// ActionInfo describes a registration. Metadata, like Session.Value, must be
// immutable when shared between concurrent requests.
type ActionInfo struct {
	Name           string
	AllowAnonymous bool
	InputType      reflect.Type
	OutputType     reflect.Type
	Metadata       any
}

// RequestContext is a snapshot for one admitted request. Action is nil when
// the name is unknown. RawPayload is nil for missing data and "null" for null.
type RequestContext struct {
	RequestID    string
	ActionName   string
	Action       *ActionInfo
	RawPayload   json.RawMessage
	ConnectionID string
	Session      *Session
}

// ActionContext adds the bound argument. Treat Payload as read-only.
type ActionContext struct {
	RequestContext
	Payload any
}

type call struct {
	connectionID string
	session      *Session
	upgrade      *http.Request
	request      *envelope
	action       *ActionInfo
}
type callKey struct{}
type boundKey struct{}
type boundInput struct{ value any }

// RequestFromContext returns an independent snapshot in filters, initializers
// and handlers. It returns false for connection hooks and unrelated contexts.
func RequestFromContext(ctx context.Context) (RequestContext, bool) {
	c, ok := ctx.Value(callKey{}).(*call)
	if !ok || c.request == nil {
		return RequestContext{}, false
	}
	req := RequestContext{
		RequestID: c.request.ID, ActionName: c.request.Action,
		RawPayload: bytes.Clone(c.request.Data), ConnectionID: c.connectionID, Session: c.session.clone(),
	}
	if c.action != nil {
		info := *c.action
		req.Action = &info
	}
	return req, true
}

// ActionFromContext is available after authorization and successful binding.
func ActionFromContext(ctx context.Context) (ActionContext, bool) {
	input, ok := ctx.Value(boundKey{}).(boundInput)
	if !ok {
		return ActionContext{}, false
	}
	req, ok := RequestFromContext(ctx)
	return ActionContext{RequestContext: req, Payload: input.value}, ok
}

// UpgradeRequest returns a copy of the HTTP upgrade request without its body.
// Headers and query parameters can contain credentials. Do not log them.
func UpgradeRequest(ctx context.Context) *http.Request {
	c, ok := ctx.Value(callKey{}).(*call)
	if !ok || c.upgrade == nil {
		return nil
	}
	return c.upgrade.Clone(ctx)
}

// Next runs the next stage at most once. Call it synchronously with the
// supplied context or a child context. A filter may instead return directly.
type Next func(context.Context) (any, error)

// RequestFilter wraps dispatch, including unknown actions and rejected calls.
type RequestFilter func(context.Context, RequestContext, Next) (any, error)

// ScopeInitializer prepares a child context for a successfully bound action.
type ScopeInitializer func(context.Context) (context.Context, error)

// ActionFilter wraps the typed handler after all initializers have run.
type ActionFilter func(context.Context, ActionContext, Next) (any, error)

// Append-only slices are snapshotted under Server.mu at admission.
type pipeline struct {
	requests     []RequestFilter
	initializers []ScopeInitializer
	actions      []ActionFilter
}

// AddRequestFilter registers an outer request middleware. First added runs first.
func (s *Server) AddRequestFilter(f RequestFilter) {
	if f == nil {
		panic("darkws: nil request filter")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipeline.requests = append(s.pipeline.requests, f)
}

// AddScopeInitializer registers a per-message context initializer.
func (s *Server) AddScopeInitializer(init ScopeInitializer) {
	if init == nil {
		panic("darkws: nil scope initializer")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipeline.initializers = append(s.pipeline.initializers, init)
}

// AddActionFilter registers middleware around bound actions. First added runs first.
func (s *Server) AddActionFilter(f ActionFilter) {
	if f == nil {
		panic("darkws: nil action filter")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.pipeline.actions = append(s.pipeline.actions, f)
}

// SetActionMetadata associates application-defined metadata with an existing
// action. Requests that have already been admitted retain their original value.
func (s *Server) SetActionMetadata(name string, metadata any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	a, ok := s.actions[name]
	if !ok {
		panic("darkws: unknown action " + name)
	}
	a.info.Metadata = metadata
	s.actions[name] = a
}

var (
	errInvalidContext = errors.New("darkws: expected a context derived from this request")
	errNextUsed       = errors.New("darkws: next already called or filter returned")
)

func chain[T any, F ~func(context.Context, T, Next) (any, error)](ctx context.Context, filters []F, snapshot func(context.Context) (T, bool), end Next) (any, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if len(filters) == 0 {
		return end(ctx)
	}
	current, ok := snapshot(ctx)
	if !ok {
		return nil, errInvalidContext
	}
	var used atomic.Bool
	defer used.Store(true)
	return filters[0](ctx, current, func(child context.Context) (any, error) {
		if used.Swap(true) {
			return nil, errNextUsed
		}
		if child == nil || child.Value(callKey{}) != ctx.Value(callKey{}) {
			return nil, errInvalidContext
		}
		return chain(child, filters[1:], snapshot, end)
	})
}

func (p pipeline) invoke(ctx context.Context, input any, handler Next) (any, error) {
	ctx = context.WithValue(ctx, boundKey{}, boundInput{input})
	for _, init := range p.initializers {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		child, err := init(ctx)
		if err != nil {
			return nil, err
		}
		if child == nil || child.Value(callKey{}) != ctx.Value(callKey{}) {
			return nil, errInvalidContext
		}
		ctx = child
	}
	return chain(ctx, p.actions, ActionFromContext, handler)
}
