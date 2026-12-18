package client

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/coder/websocket"
)

// TimeoutStage identifies a client-owned deadline. A caller deadline keeps
// its original context error instead.
type TimeoutStage string

const (
	TimeoutConnection TimeoutStage = "connection"
	TimeoutSend       TimeoutStage = "send"
	TimeoutResponse   TimeoutStage = "response"
	TimeoutControl    TimeoutStage = "control"
	TimeoutPong       TimeoutStage = "pong"
	TimeoutClose      TimeoutStage = "close"
)

// TimeoutError matches context.DeadlineExceeded through errors.Is.
type TimeoutError struct{ Stage TimeoutStage }

func (e *TimeoutError) Error() string { return "darkws: " + string(e.Stage) + " timeout" }
func (e *TimeoutError) Unwrap() error { return context.DeadlineExceeded }
func (e *TimeoutError) Timeout() bool { return true }

func withTimeout(ctx context.Context, d time.Duration, stage TimeoutStage) (context.Context, context.CancelFunc) {
	if d == NoTimeout {
		return context.WithCancel(ctx)
	}
	return context.WithTimeoutCause(ctx, d, &TimeoutError{Stage: stage})
}

// ConnectionError exposes status codes without including request credentials
// or the peer-provided CloseReason in the error message.
type ConnectionError struct {
	// Sent means a request write may have reached the server on any attempt.
	Sent        bool
	HTTPStatus  int
	CloseStatus int
	CloseReason string
	cause       error
}

func (e *ConnectionError) Error() string {
	if e.cause == nil {
		return ErrDisconnected.Error()
	}
	if e.HTTPStatus != 0 {
		return fmt.Sprintf("%v: upgrade HTTP %d", e.cause, e.HTTPStatus)
	}
	if e.CloseStatus != 0 {
		return fmt.Sprintf("%v: WebSocket close %d", e.cause, e.CloseStatus)
	}
	return e.cause.Error()
}
func (e *ConnectionError) Unwrap() error { return e.cause }

func transportError(err error) error {
	e := &ConnectionError{cause: ErrDisconnected}
	var closed websocket.CloseError
	if errors.As(err, &closed) {
		e.CloseStatus = int(closed.Code)
		e.CloseReason = closed.Reason
	}
	return e
}
