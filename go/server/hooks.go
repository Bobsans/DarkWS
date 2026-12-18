package server

import (
	"context"
	"errors"
	"log/slog"

	"github.com/coder/websocket"
)

// ConnectionHooks run in registration order. SessionFromContext, ConnectionID,
// Self and UpgradeRequest are available in all hooks. Nil callbacks are skipped.
type ConnectionHooks struct {
	// OnOpen runs after registration and before request dispatch.
	OnOpen func(context.Context) error
	// OnAuthenticated sees the new session, including nil on logout, and
	// receives a copy of the previous session before the command is acknowledged.
	OnAuthenticated func(ctx context.Context, previous *Session) error
	// OnClose runs after removal with a fresh shutdown deadline.
	OnClose func(context.Context) error
}

// AddConnectionHooks registers callbacks for subsequently opened connections.
// An error or panic during open or session replacement stops that connection.
// Close callbacks are isolated so the remaining callbacks still run.
func (s *Server) AddConnectionHooks(h ConnectionHooks) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.hooks = append(s.hooks, h)
}

func (c *connection) hookContext(ctx context.Context, session *Session) context.Context {
	return context.WithValue(ctx, callKey{}, &call{connectionID: c.id, session: session, upgrade: c.upgrade})
}

func invokeHook(ctx context.Context, fn func(context.Context) error) (err error) {
	defer func() {
		if recover() != nil {
			err = errors.New("darkws: connection hook failed")
		}
	}()
	return fn(ctx)
}

func (c *connection) opened() error {
	if len(c.hooks) == 0 {
		return nil
	}
	c.server.mu.RLock()
	ctx := c.hookContext(c.ctx, c.session)
	c.server.mu.RUnlock()
	for _, h := range c.hooks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if h.OnOpen != nil {
			if err := invokeHook(ctx, h.OnOpen); err != nil {
				c.hookFailed("open")
				return err
			}
		}
	}
	return nil
}

func (c *connection) setSession(session *Session) error {
	if err := c.ctx.Err(); err != nil {
		return err
	}
	c.server.mu.Lock()
	if c.draining() || c.ctx.Err() != nil {
		c.server.mu.Unlock()
		return context.Canceled
	}
	previous := c.session
	c.server.replaceSessionLocked(c, session)
	c.server.mu.Unlock()
	if len(c.hooks) == 0 {
		return nil
	}
	ctx := c.hookContext(c.ctx, session)
	for _, h := range c.hooks {
		if err := ctx.Err(); err != nil {
			return err
		}
		if h.OnAuthenticated != nil {
			if err := invokeHook(ctx, func(ctx context.Context) error { return h.OnAuthenticated(ctx, previous.clone()) }); err != nil {
				c.hookFailed("authenticated")
				return err
			}
		}
	}
	return nil
}

func (c *connection) cleanup() {
	defer close(c.done)
	c.completed()
	if c.draining() && c.ctx.Err() == nil {
		select {
		case <-c.idle:
			if c.ws != nil {
				if c.server.stopping.Err() != nil {
					c.ws.Close(websocket.StatusGoingAway, "server shutdown")
				} else {
					c.ws.Close(websocket.StatusNormalClosure, "")
				}
			}
		case <-c.ctx.Done():
		}
	}
	c.server.mu.Lock()
	finalSession := c.session
	c.server.replaceSessionLocked(c, nil)
	delete(c.server.connections, c.id)
	c.server.allRecipients.Store(nil)
	c.server.metrics.closed.Add(1)
	c.server.mu.Unlock()
	c.cancel()
	c.server.log(slog.LevelDebug, "darkws.connection.closed", slog.String("connection_id", c.id))
	if len(c.hooks) == 0 {
		return
	}
	// Wait for canceled actions to leave their request scopes. Close hooks share
	// the remaining deadline, independent of the canceled connection context.
	deadline, cancel := context.WithTimeout(context.WithoutCancel(c.ctx), c.server.opts.ShutdownTimeout)
	defer cancel()
	stop := context.AfterFunc(c.server.forced, cancel)
	defer stop()
	ctx := c.hookContext(deadline, finalSession)
	select {
	case <-c.idle:
	case <-ctx.Done():
	}
	for _, h := range c.hooks {
		if h.OnClose == nil {
			continue
		}
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := invokeHook(ctx, h.OnClose); err != nil {
				c.hookFailed("close")
			}
		}()
		select {
		case <-done:
		case <-ctx.Done():
		}
	}
}
