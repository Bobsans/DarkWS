package server

import (
	"context"
	"log/slog"
)

// Draining stops admission without canceling previously admitted requests.
func (c *connection) draining() bool {
	select {
	case <-c.drain:
		return true
	default:
		return false
	}
}

func (c *connection) beginDrainLocked() {
	if !c.draining() {
		close(c.drain)
	}
}

func (c *connection) completed() {
	if c.pending.Add(-1) == 0 {
		close(c.idle)
	}
}

// An admitted handler may publish its final notifications during shutdown.
func (s *Server) admittedLocked(ctx context.Context) bool {
	info, ok := ctx.Value(callKey{}).(*call)
	return ok && info.request != nil && s.connections[info.connectionID] != nil
}

// CloseConnection stops accepting requests on one local socket, waits for
// admitted calls and closes the socket gracefully. Unknown IDs are a no-op.
// From the socket's own action or hook this only initiates the close so that
// the caller can finish its work. Use Disconnect for an immediate abort.
func (s *Server) CloseConnection(ctx context.Context, id string) error {
	s.mu.Lock()
	c := s.connections[id]
	if c != nil {
		c.beginDrainLocked()
	}
	s.mu.Unlock()
	if c == nil || ConnectionID(ctx) == id {
		return nil
	}
	wait, cancel := context.WithTimeout(ctx, s.opts.ShutdownTimeout)
	defer cancel()
	select {
	case <-c.done:
		return nil
	case <-wait.Done():
		c.cancel()
		if c.ws != nil {
			go c.ws.CloseNow()
		}
		return wait.Err()
	}
}

// Shutdown stops upgrades and new requests, drains replies, closes WebSockets,
// waits for close hooks and releases the backplane subscription. Call alongside
// http.Server.Shutdown from outside handlers. The earlier of ctx's deadline
// and ShutdownTimeout bounds the wait. Expiration aborts remaining sockets.
func (s *Server) Shutdown(ctx context.Context) error {
	s.beginShutdown(false)
	wait, cancel := context.WithTimeout(ctx, s.opts.ShutdownTimeout)
	defer cancel()
	select {
	case <-s.stopped:
		return s.releaseErr
	case <-wait.Done():
		s.force()
		s.abortRemaining()
		go s.releaseSubscription()
		if wait.Err() == context.DeadlineExceeded {
			s.metrics.timeouts.Add(1)
			s.log(slog.LevelWarn, "darkws.shutdown.timeout")
		}
		return wait.Err()
	}
}

// Close immediately cancels active calls and aborts sockets without waiting
// for handlers or hooks. It can interrupt an ongoing graceful shutdown.
func (s *Server) Close() error {
	s.beginShutdown(true)
	s.releaseSubscription()
	return s.releaseErr
}

func (s *Server) beginShutdown(force bool) {
	s.mu.Lock()
	if !s.closed {
		s.closed = true
		s.stop()
		for _, c := range s.connections {
			if force {
				c.cancel()
			}
			c.beginDrainLocked()
		}
		// All Add calls are protected by mu and reject a closed server.
		go func() {
			s.workers.Wait()
			s.releaseSubscription()
			close(s.stopped)
		}()
	}
	s.mu.Unlock()
	if force {
		s.abortRemaining()
	}
}

func (s *Server) abortRemaining() {
	s.mu.RLock()
	sockets := make([]*connection, 0, len(s.connections))
	for _, c := range s.connections {
		sockets = append(sockets, c)
	}
	s.mu.RUnlock()
	for _, c := range sockets {
		c.cancel()
		if c.ws != nil {
			go c.ws.CloseNow()
		}
	}
}

// Never hold the registry lock across user-defined backplane operations.
func (s *Server) releaseSubscription() {
	s.release.Do(func() {
		s.mu.Lock()
		sub := s.subscription
		s.subscription = nil
		s.mu.Unlock()
		if sub != nil {
			s.releaseErr = sub.Close()
		}
	})
}
