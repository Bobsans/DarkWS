package server

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/payload"
)

// NoData marks an action with no argument or a successful reply without data.
// Return a nil pointer or interface instead to emit explicit JSON null.
type NoData struct{}

// ActionOption configures access to an action.
type ActionOption int

// AllowAnonymous permits calls without an authenticated session.
const AllowAnonymous ActionOption = 1

type action struct {
	info   ActionInfo
	invoke func(context.Context, json.RawMessage, pipeline) (any, error)
}

// SessionFromContext returns the session captured at admission or for a hook.
func SessionFromContext(ctx context.Context) *Session {
	info, ok := ctx.Value(callKey{}).(*call)
	if !ok {
		return nil
	}
	return info.session.clone()
}

// ConnectionID identifies the calling socket.
func ConnectionID(ctx context.Context) string {
	info, ok := ctx.Value(callKey{}).(*call)
	if !ok {
		return ""
	}
	return info.connectionID
}

// Handle registers a typed action. Actions require a session unless AllowAnonymous
// is specified. As with http.ServeMux, duplicate registrations panic.
func Handle[In, Out any](s *Server, name string, fn func(context.Context, In) (Out, error), options ...ActionOption) {
	if strings.TrimSpace(name) == "" || strings.TrimSpace(name) != name || fn == nil {
		panic("darkws: invalid action")
	}
	a := action{info: ActionInfo{Name: name, InputType: reflect.TypeFor[In](), OutputType: reflect.TypeFor[Out]()}}
	for _, option := range options {
		if option != AllowAnonymous {
			panic("darkws: invalid action option")
		}
		a.info.AllowAnonymous = true
	}
	a.invoke = func(ctx context.Context, raw json.RawMessage, p pipeline) (any, error) {
		var input In
		if _, empty := any(input).(NoData); !empty {
			var err error
			if s.opts.UnmarshalPayload != nil && len(raw) > 0 {
				err = s.opts.UnmarshalPayload(raw, &input)
			} else {
				err = payload.Decode(raw, &input)
			}
			if err != nil {
				return nil, Error(s.opts.InvalidRequestError)
			}
		}
		return p.invoke(ctx, input, func(ctx context.Context) (any, error) { return fn(ctx, input) })
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.actions[name]; exists {
		panic("darkws: duplicate action " + name)
	}
	s.actions[name] = a
}

// Protocol error codes used unless overridden in Options.
const (
	InvalidRequest        = "darkws:error:invalid-request"
	InvalidAction         = "darkws:error:invalid-action"
	AuthorizationRequired = "darkws:error:authorization-required"
	RequestFailed         = "darkws:error:request-failed"
	Busy                  = "darkws:error:busy"
)

// ResponseError is a public failure. Filters can inspect it with errors.As.
// Error constructs one with NoData when details are omitted.
type ResponseError struct {
	Code string
	Data any
}

func (e *ResponseError) Error() string { return e.Code }

// Error explicitly exposes an application code and optional details to the client.
// Other errors and panics are reported as RequestFailed.
func Error(code string, details ...any) error {
	if strings.TrimSpace(code) == "" || len(details) > 1 {
		return errors.New("darkws: invalid response error")
	}
	e := &ResponseError{Code: code, Data: NoData{}}
	if len(details) == 1 {
		e.Data = details[0]
	}
	return e
}

type envelope struct {
	ID     string          `json:"id"`
	Action string          `json:"action,omitempty"`
	Error  string          `json:"error,omitempty"`
	Data   json.RawMessage `json:"data,omitempty"`
}

func (s *Server) marshal(value any) ([]byte, error) {
	if s.opts.MarshalPayload == nil {
		return json.Marshal(value)
	}
	raw, err := s.opts.MarshalPayload(value)
	if err == nil && !json.Valid(raw) {
		return nil, errors.New("darkws: invalid JSON payload")
	}
	return raw, err
}

func (s *Server) encode(message envelope, value any) ([]byte, error) {
	if _, empty := value.(NoData); !empty {
		data, err := s.marshal(value)
		if err != nil {
			return nil, err
		}
		message.Data = data
	}
	return json.Marshal(message)
}

func (s *Server) run(ctx context.Context, p pipeline, a action, info *call) (result []byte) {
	request := info.request
	start := time.Now()
	s.metrics.requests.Add(1)
	s.metrics.active.Add(1)
	outcome := "completed"
	defer func() {
		if recover() != nil {
			outcome = "panic"
			result = nil
		}
		if result == nil {
			result, _ = json.Marshal(envelope{ID: request.ID, Error: s.opts.RequestFailedError})
		}
		if ctx.Err() != nil {
			outcome = "canceled"
		}
		s.requestFinished(info, start, outcome)
	}()
	ctx = context.WithValue(ctx, callKey{}, info)
	value, err := chain(ctx, p.requests, RequestFromContext, func(ctx context.Context) (any, error) {
		if info.action == nil {
			return nil, Error(s.opts.InvalidActionError)
		}
		if !a.info.AllowAnonymous && info.session == nil {
			return nil, Error(s.opts.AuthorizationRequiredError)
		}
		return a.invoke(ctx, request.Data, p)
	})
	reply := envelope{ID: request.ID}
	if err != nil {
		var exposed *ResponseError
		if !errors.As(err, &exposed) || exposed == nil || strings.TrimSpace(exposed.Code) == "" {
			outcome = "failed"
			return nil
		}
		reply.Error = exposed.Code
		switch exposed.Code {
		case s.opts.InvalidRequestError:
			outcome = "invalid_request"
		case s.opts.InvalidActionError:
			outcome = "invalid_action"
		case s.opts.AuthorizationRequiredError:
			outcome = "authorization_required"
		default:
			outcome = "rejected"
		}
		value = exposed.Data
	}
	result, err = s.encode(reply, value)
	if err != nil {
		outcome = "encode_error"
	}
	return result
}
