package client

import (
	"context"
	"errors"
	"log/slog"
	"sync/atomic"

	"github.com/Bobsans/DarkWS/go/v5/internal/diagnostics"
)

// Stats combines current client state with cumulative counters across cycles.
// Requests counts logical calls. Retries counts additional attempts, regardless
// of whether a socket became ready. RequestErrors precedes typed result decoding.
type Stats struct {
	State                                                                 State
	PendingRequests, Subscriptions                                        int
	ConnectionAttempts, Connections, Reconnections                        uint64
	Requests, RequestErrors, Retries, ResponseTimeouts                    uint64
	Notifications, SubscriptionOverflows, BackgroundErrors, DroppedErrors uint64
}

type counters struct {
	attempts, connections, reconnections         atomic.Uint64
	requests, failed, retries, timeouts          atomic.Uint64
	notifications, overflow, background, dropped atomic.Uint64
}

// Stats reads counters without resetting them.
func (c *Client) Stats() Stats {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := &c.metrics
	return Stats{
		State: c.state, PendingRequests: len(c.slots), Subscriptions: len(c.subscriptions),
		ConnectionAttempts: m.attempts.Load(), Connections: m.connections.Load(), Reconnections: m.reconnections.Load(),
		Requests: m.requests.Load(), RequestErrors: m.failed.Load(), Retries: m.retries.Load(), ResponseTimeouts: m.timeouts.Load(),
		Notifications: m.notifications.Load(), SubscriptionOverflows: m.overflow.Load(),
		BackgroundErrors: m.background.Load(), DroppedErrors: m.dropped.Load(),
	}
}

// Never forward error strings, query parameters, close reasons, payloads or
// application-controlled identifiers to the configured diagnostics sink.
func (c *Client) logFailure(event string, level slog.Level, err error) {
	if c.opts.Logger == nil {
		return
	}
	reason := "other"
	var conn *ConnectionError
	var timeout *TimeoutError
	var response *ResponseError
	var notification *NotificationError
	switch {
	case errors.As(err, &notification):
		reason = "notification"
	case errors.As(err, &response):
		reason = "response"
	case errors.As(err, &timeout):
		reason = "timeout"
	case errors.Is(err, ErrAuthentication):
		reason = "authentication"
	case errors.Is(err, ErrConfiguration):
		reason = "configuration"
	case errors.Is(err, ErrProtocol):
		reason = "protocol"
	case errors.Is(err, ErrSlowConsumer):
		reason = "slow_consumer"
	case errors.Is(err, ErrDisconnected):
		reason = "disconnected"
	case errors.Is(err, context.Canceled):
		reason = "canceled"
	case errors.Is(err, context.DeadlineExceeded):
		reason = "deadline"
	}
	attrs := []slog.Attr{slog.String("reason", reason)}
	if timeout != nil {
		switch timeout.Stage {
		case TimeoutConnection, TimeoutSend, TimeoutResponse, TimeoutControl, TimeoutPong, TimeoutClose:
			attrs = append(attrs, slog.String("stage", string(timeout.Stage)))
		}
	}
	if notification == nil && errors.As(err, &conn) {
		if conn.HTTPStatus != 0 {
			attrs = append(attrs, slog.Int("http_status", conn.HTTPStatus))
		}
		if conn.CloseStatus != 0 {
			attrs = append(attrs, slog.Int("close_status", conn.CloseStatus))
		}
	}
	diagnostics.Log(c.opts.Logger, level, event, attrs...)
}
