package server

import (
	"context"
	"errors"
	"net/http"
	"strings"
)

// LocalServer is an isolated in-process dispatcher for tests and benchmarks.
// The underlying server rejects HTTP upgrades and external backplanes.
type LocalServer struct {
	server    *Server
	published func(BroadcastMessage)
}

// NewLocal builds a dispatcher. The optional observer receives every publication,
// including local and unmatched targets. It must treat Data as read-only.
func NewLocal(opts *Options, published func(BroadcastMessage)) *LocalServer {
	local := &LocalServer{server: New(opts), published: published}
	local.server.local = local
	return local
}

// Server returns the server used for normal action and filter registration.
func (l *LocalServer) Server() *Server { return l.server }

// LocalConnection supplies an application-owned sink instead of a WebSocket.
type LocalConnection struct{ c *connection }

// Open registers a synthetic connection. A nil session is anonymous. The sink
// may run concurrently and must copy bytes it retains. No transport hooks run.
func (l *LocalServer) Open(session *Session, upgrade *http.Request, sink func(context.Context, []byte) error) (*LocalConnection, error) {
	if sink == nil {
		return nil, errors.New("darkws: missing local sink")
	}
	if session != nil && strings.TrimSpace(session.ID) == "" {
		return nil, errors.New("darkws: empty session id")
	}
	if upgrade == nil {
		upgrade, _ = http.NewRequest(http.MethodGet, "http://localhost/ws", nil)
	}
	c, err := l.server.register(upgrade, session.clone(), nil, sink)
	if err != nil {
		return nil, err
	}
	go func() {
		defer c.server.workers.Done()
		select {
		case <-c.ctx.Done():
		case <-c.drain:
		}
		c.cleanup()
	}()
	return &LocalConnection{c}, nil
}

func (l *LocalConnection) ID() string   { return l.c.id }
func (l *LocalConnection) IsOpen() bool { return l.c.ctx.Err() == nil && !l.c.draining() }

// Close unregisters the recipient and cancels outstanding actions.
func (l *LocalConnection) Close() error {
	l.c.cancel()
	<-l.c.done
	return nil
}

// Scope initializes connection and session access for a direct handler call.
// Its caller must release the context. It bypasses authorization and filters.
func (l *LocalConnection) Scope(parent context.Context) (context.Context, context.CancelFunc) {
	c := l.c
	ctx, cancel := context.WithCancel(parent)
	stop := context.AfterFunc(c.ctx, cancel)
	if !l.IsOpen() {
		cancel()
	}
	c.server.mu.RLock()
	scoped := c.hookContext(ctx, c.session)
	c.server.mu.RUnlock()
	return scoped, func() { stop(); cancel() }
}

// Invoke validates a JSON request and dispatches it synchronously. The reply
// is both written to the sink and returned separately from any broadcasts.
// Uncorrelatable input is ignored, as on the WebSocket server.
func (l *LocalConnection) Invoke(parent context.Context, wire []byte) ([]byte, error) {
	if err := parent.Err(); err != nil {
		return nil, err
	}
	if !l.IsOpen() {
		return nil, http.ErrServerClosed
	}
	c := l.c
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	stop := context.AfterFunc(c.ctx, cancel)
	defer stop()
	request, rejected := c.parseRequest(wire)
	if rejected != nil {
		return rejected, c.write(ctx, rejected, c.server.opts.SendTimeout)
	}
	if request.ID == "" {
		return nil, nil
	}
	p, a, info := c.prepare(request)
	if info == nil {
		return nil, http.ErrServerClosed
	}
	return c.dispatch(ctx, p, a, info)
}
