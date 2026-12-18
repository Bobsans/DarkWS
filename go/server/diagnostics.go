package server

import (
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/diagnostics"
)

// Stats is a point-in-time view of this server. Counters are cumulative.
// Request outcomes cover dispatch and encoding. Socket writes are counted
// separately. Broadcast deliveries count successful writes to local sockets.
type Stats struct {
	ActiveConnections                                          int
	ConnectionsOpened, ConnectionsClosed                       uint64
	ActiveRequests                                             int64
	Requests, Completed, Rejected, Failed, Canceled            uint64
	RequestDuration                                            time.Duration
	Malformed, Busy, QueueOverflows                            uint64
	AuthenticationErrors, AuthenticationRejections, HookErrors uint64
	Broadcasts, PublishErrors, Deliveries, WriteErrors         uint64
	BackplaneReceived, InvalidBroadcasts, ShutdownTimeouts     uint64
}

type counters struct {
	opened, closed                                  atomic.Uint64
	active                                          atomic.Int64
	requests, completed, rejected, failed, canceled atomic.Uint64
	duration                                        atomic.Int64
	malformed, busy, overflow                       atomic.Uint64
	authErrors, authRejected, hooks                 atomic.Uint64
	broadcasts, publishErrors, delivered, writes    atomic.Uint64
	received, invalid, timeouts                     atomic.Uint64
}

// Stats reads counters without resetting them or opening an exporter.
func (s *Server) Stats() Stats {
	m := &s.metrics
	s.mu.RLock()
	stats := Stats{ActiveConnections: len(s.connections), ConnectionsOpened: m.opened.Load(), ConnectionsClosed: m.closed.Load()}
	s.mu.RUnlock()
	stats.ActiveRequests = m.active.Load()
	stats.Requests, stats.Completed, stats.Rejected = m.requests.Load(), m.completed.Load(), m.rejected.Load()
	stats.Failed, stats.Canceled = m.failed.Load(), m.canceled.Load()
	stats.RequestDuration = time.Duration(m.duration.Load())
	stats.Malformed, stats.Busy, stats.QueueOverflows = m.malformed.Load(), m.busy.Load(), m.overflow.Load()
	stats.AuthenticationErrors, stats.AuthenticationRejections, stats.HookErrors = m.authErrors.Load(), m.authRejected.Load(), m.hooks.Load()
	stats.Broadcasts, stats.PublishErrors = m.broadcasts.Load(), m.publishErrors.Load()
	stats.Deliveries, stats.WriteErrors = m.delivered.Load(), m.writes.Load()
	stats.BackplaneReceived, stats.InvalidBroadcasts, stats.ShutdownTimeouts = m.received.Load(), m.invalid.Load(), m.timeouts.Load()
	return stats
}

// Pass only fixed labels, registered names, generated connection IDs and
// numeric measurements. Request contexts may carry credentials.
func (s *Server) log(level slog.Level, event string, attrs ...slog.Attr) {
	diagnostics.Log(s.opts.Logger, level, event, attrs...)
}

func (s *Server) requestFinished(info *call, start time.Time, outcome string) {
	m := &s.metrics
	elapsed := time.Since(start)
	m.active.Add(-1)
	m.duration.Add(int64(elapsed))
	level := slog.LevelDebug
	switch outcome {
	case "completed":
		m.completed.Add(1)
	case "failed", "panic", "encode_error":
		m.failed.Add(1)
		level = slog.LevelError
	case "canceled":
		m.canceled.Add(1)
	default:
		m.rejected.Add(1)
	}
	if s.opts.Logger != nil {
		name := "<unknown>"
		if info.action != nil {
			name = info.action.Name
		}
		s.log(level, "darkws.request", slog.String("action", name), slog.String("outcome", outcome),
			slog.String("connection_id", info.connectionID), slog.Duration("duration", elapsed))
	}
}

func (s *Server) invalidBroadcast() {
	s.metrics.invalid.Add(1)
	s.log(slog.LevelWarn, "darkws.backplane.invalid")
}

func (c *connection) hookFailed(hook string) {
	c.server.metrics.hooks.Add(1)
	c.server.log(slog.LevelWarn, "darkws.hook.failed", slog.String("hook", hook), slog.String("connection_id", c.id))
}

func (c *connection) malformed() {
	c.server.metrics.malformed.Add(1)
	c.server.log(slog.LevelDebug, "darkws.request.malformed", slog.String("connection_id", c.id))
}
