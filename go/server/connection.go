package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

type connection struct {
	server  *Server
	writer  chan struct{}
	ws      *websocket.Conn
	sink    func(context.Context, []byte) error
	id      string
	ctx     context.Context
	cancel  context.CancelFunc
	session *Session // replaced under server.mu, immutable after publication
	upgrade *http.Request
	hooks   []ConnectionHooks
	drain   chan struct{} // closed under server.mu to stop admission
	pending atomic.Int64
	idle    chan struct{} // dispatcher and admitted actions have returned
	done    chan struct{} // cleanup and close hooks have finished
}

func (c *connection) abort() {
	c.cancel()
	if c.ws != nil {
		c.ws.CloseNow()
	}
}

// SendText writes one UTF-8 message to a local connection without a DarkWS envelope.
func (s *Server) SendText(ctx context.Context, id, text string) error {
	if !utf8.ValidString(text) {
		return errors.New("darkws: invalid UTF-8")
	}
	s.mu.RLock()
	c := s.connections[id]
	s.mu.RUnlock()
	if c == nil || c.draining() {
		return errors.New("darkws: connection unavailable")
	}
	return c.write(ctx, []byte(text), s.opts.SendTimeout)
}

// Start the write timeout only after previous writes on this socket complete.
func (c *connection) lockWriter(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	select {
	case c.writer <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-c.ctx.Done():
		return c.ctx.Err()
	}
}

func (c *connection) write(ctx context.Context, data []byte, timeout time.Duration) error {
	if c.ws != nil {
		if err := c.lockWriter(ctx); err != nil {
			return err
		}
		defer func() { <-c.writer }()
	}
	send, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return c.writeMessage(send, data)
}

func (c *connection) writeMessage(send context.Context, data []byte) error {
	var err error
	if c.sink != nil {
		if err := c.ctx.Err(); err != nil {
			return err
		}
		err = c.sink(send, data)
	} else {
		err = c.ws.Write(send, websocket.MessageText, data)
	}
	if err != nil {
		c.server.metrics.writes.Add(1)
		c.server.log(slog.LevelWarn, "darkws.write.failed", slog.String("connection_id", c.id))
		c.abort()
		return err
	}
	return nil
}

func (c *connection) send(data []byte) {
	_ = c.write(c.ctx, data, c.server.opts.SendTimeout)
}

func (c *connection) reject(id, code string) {
	msg, _ := json.Marshal(envelope{ID: id, Error: code})
	c.send(msg)
}

// Transport PONGs and text pings have independent deadlines.
func (c *connection) keepAlive() {
	timer := time.NewTicker(c.server.opts.KeepAliveInterval)
	defer timer.Stop()
	for {
		select {
		case <-timer.C:
			ctx, cancel := context.WithTimeout(c.ctx, c.server.opts.KeepAliveTimeout)
			err := c.ws.Ping(ctx)
			cancel()
			if err != nil {
				c.abort()
				return
			}
		case <-c.ctx.Done():
			return
		case <-c.drain:
			return
		}
	}
}

// A partial message must keep making progress. Control frames do not reset this timer.
func (c *connection) receive() (websocket.MessageType, []byte, error) {
	ctx, cancel := context.WithCancel(c.ctx)
	defer cancel()
	idle := c.server.opts.ReceiveIdleTimeout
	timer := time.AfterFunc(idle, cancel)
	defer timer.Stop()
	typ, r, err := c.ws.Reader(ctx)
	if err != nil {
		return typ, nil, err
	}
	var buf bytes.Buffer
	var chunk [4096]byte
	for {
		timer.Reset(idle)
		n, err := r.Read(chunk[:])
		buf.Write(chunk[:n])
		if err == io.EOF {
			return typ, buf.Bytes(), nil
		}
		if err != nil {
			return typ, nil, err
		}
	}
}

func (c *connection) read(queue chan<- []byte, pings chan<- struct{}) {
	defer c.cancel()
	for {
		typ, data, err := c.receive()
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			c.ws.Close(websocket.StatusUnsupportedData, "expected text")
			return
		}
		if !utf8.Valid(data) {
			c.ws.Close(websocket.StatusInvalidFramePayloadData, "invalid UTF-8")
			return
		}
		// Keep reading the peer's close frame while the last replies flush.
		if c.draining() {
			continue
		}
		if string(data) == "ping" {
			select {
			case pings <- struct{}{}:
			default:
			}
			continue
		}
		select {
		case queue <- data:
		case <-c.ctx.Done():
			return
		default:
			c.server.metrics.overflow.Add(1)
			c.server.log(slog.LevelWarn, "darkws.queue.full", slog.String("connection_id", c.id))
			c.ws.Close(websocket.StatusPolicyViolation, "admission queue full")
			return
		}
	}
}

func (c *connection) serve(r *http.Request) {
	limit := c.server.opts.MaxConcurrentRequestsPerConnection
	slots := make(chan struct{}, limit)
	incoming := make(chan []byte, limit+4)
	queue := make(chan []byte, limit+4)
	places := make(chan struct{}, limit)
	capacity := make(chan struct{}, limit+4)
	pings := make(chan struct{}, 1)
	go c.read(incoming, pings)
	if c.opened() != nil {
		return
	}
	go c.keepAlive()
	go func() {
		for {
			select {
			case <-c.ctx.Done():
				return
			case <-c.drain:
				return
			case <-pings:
				c.send([]byte("pong"))
			}
		}
	}()
	go c.enqueue(incoming, queue, places, capacity)
	for {
		select {
		case <-c.ctx.Done():
			return
		case <-c.drain:
			return
		case data := <-queue:
			if c.ctx.Err() != nil || c.draining() {
				return
			}
			switch {
			case string(data) == "logout":
				<-capacity
				if c.setSession(nil) != nil {
					return
				}
				c.send([]byte("logout:success"))
			case bytes.HasPrefix(data, []byte("auth:")):
				<-capacity
				if c.login(r, string(data[len("auth:"):])) != nil {
					return
				}
			default:
				c.admit(data, slots)
				<-places
				<-capacity
			}
		}
	}
}

// Hold both permits until dispatch, including while the head waits for an action slot.
func (c *connection) enqueue(incoming <-chan []byte, queue chan<- []byte, places, capacity chan struct{}) {
	for {
		var data []byte
		select {
		case <-c.ctx.Done():
			return
		case <-c.drain:
			return
		case data = <-incoming:
		}
		if string(data) == "logout" || bytes.HasPrefix(data, []byte("auth:")) {
			select {
			case capacity <- struct{}{}:
			default:
				c.server.metrics.overflow.Add(1)
				c.ws.Close(websocket.StatusPolicyViolation, "command queue full")
				c.cancel()
				return
			}
		} else if !c.reserve(places, capacity) {
			if c.ctx.Err() != nil || c.draining() {
				return
			}
			req, rejection := c.parseRequest(data)
			if rejection != nil {
				c.send(rejection)
			} else if req.ID != "" {
				c.server.metrics.busy.Add(1)
				c.server.log(slog.LevelDebug, "darkws.request.busy", slog.String("connection_id", c.id))
				c.reject(req.ID, c.server.opts.BusyError)
			}
			continue
		}
		queue <- data
	}
}

func (c *connection) reserve(places, capacity chan struct{}) bool {
	// Avoid a timer allocation on the normal unsaturated path.
	if len(places) < cap(places) && len(capacity) < cap(capacity) {
		// This admission worker is the only sender on both channels.
		places <- struct{}{}
		capacity <- struct{}{}
		return true
	}
	timer := time.NewTimer(c.server.opts.RequestQueueTimeout)
	defer timer.Stop()
	select {
	case places <- struct{}{}:
	case <-timer.C:
		return false
	case <-c.ctx.Done():
		return false
	case <-c.drain:
		return false
	}
	select {
	case capacity <- struct{}{}:
		return true
	case <-timer.C:
	case <-c.ctx.Done():
	case <-c.drain:
	}
	<-places
	return false
}

func (c *connection) login(r *http.Request, token string) error {
	if strings.TrimSpace(token) != "" {
		if session, err := c.server.authenticate(c.ctx, r, token); err == nil && session != nil {
			if err := c.setSession(session); err != nil {
				return err
			}
			c.send([]byte("auth:success"))
			return nil
		}
	}
	c.server.metrics.authRejected.Add(1)
	c.server.log(slog.LevelDebug, "darkws.authentication.rejected", slog.String("connection_id", c.id))
	if !c.server.opts.KeepSessionOnFailedAuthentication {
		if err := c.setSession(nil); err != nil {
			return err
		}
	}
	c.send([]byte("auth:failed"))
	return nil
}

func (c *connection) parseRequest(data []byte) (envelope, []byte) {
	opts := &c.server.opts
	var request envelope
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil || json.Unmarshal(fields["id"], &request.ID) != nil || string(fields["id"]) == "null" {
		c.malformed()
		return envelope{}, nil
	}
	if request.ID == "@" || request.ID == "@auth" {
		c.malformed()
		msg, _ := json.Marshal(envelope{ID: "", Error: opts.InvalidRequestError})
		return envelope{}, msg
	}
	if strings.TrimSpace(request.ID) == "" || json.Unmarshal(fields["action"], &request.Action) != nil || strings.TrimSpace(request.Action) == "" {
		c.malformed()
		msg, _ := json.Marshal(envelope{ID: request.ID, Error: opts.InvalidRequestError})
		return envelope{}, msg
	}
	request.Data = fields["data"]
	return request, nil
}

func (c *connection) admit(data []byte, slots chan struct{}) {
	request, rejection := c.parseRequest(data)
	if rejection != nil {
		c.send(rejection)
		return
	}
	if request.ID == "" {
		return
	}
	select {
	case slots <- struct{}{}:
	case <-c.ctx.Done():
		return
	case <-c.drain:
		return
	}
	p, a, info := c.prepare(request)
	if info == nil {
		<-slots
		return
	}
	go func() {
		defer func() { <-slots }()
		c.dispatch(c.ctx, p, a, info)
	}()
}

func (c *connection) prepare(request envelope) (pipeline, action, *call) {
	c.server.mu.RLock()
	defer c.server.mu.RUnlock()
	if c.draining() || c.ctx.Err() != nil {
		return pipeline{}, action{}, nil
	}
	a, ok := c.server.actions[request.Action]
	p := c.server.pipeline
	info := &call{connectionID: c.id, session: c.session, upgrade: c.upgrade, request: &request}
	c.pending.Add(1)
	// A peer may disconnect while its canceled handler is still unwinding.
	// Shutdown must observe that work even after the socket leaves the registry.
	c.server.workers.Add(1)
	if ok {
		info.action = &a.info
	}
	return p, a, info
}

func (c *connection) dispatch(parent context.Context, p pipeline, a action, info *call) ([]byte, error) {
	defer c.server.workers.Done()
	defer c.completed()
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	result := c.server.run(ctx, p, a, info)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return result, c.write(ctx, result, c.server.opts.SendTimeout)
}
