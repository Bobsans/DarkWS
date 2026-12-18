package client

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/coder/websocket"
)

type connection struct {
	client       *Client
	ws           *websocket.Conn
	ctx          context.Context
	cancel       context.CancelCauseFunc
	commands     chan struct{}
	writer       chan struct{}
	pong         chan struct{}
	mu           sync.Mutex
	lastActivity time.Time
	pending      map[string]chan reply
	control      *command
	// Protected by client.mu once the reader starts.
	authenticating bool
	restoreError   error
}

type command struct {
	kind    string
	version uint64
	result  chan error
}

type reply struct {
	data json.RawMessage
	err  error
}

func newConnection(c *Client, ws *websocket.Conn, lifetime context.Context) *connection {
	ctx, cancel := context.WithCancelCause(lifetime)
	return &connection{client: c, ws: ws, ctx: ctx, cancel: cancel, lastActivity: time.Now(),
		commands: make(chan struct{}, 1), writer: make(chan struct{}, 1), pong: make(chan struct{}, 1),
		pending: make(map[string]chan reply)}
}

func (s *connection) fail(err error) {
	s.cancel(err)
	s.ws.CloseNow()
}

func (s *connection) write(ctx context.Context, data []byte, cmd *command) error {
	return s.writeFrame(ctx, data, cmd, false, nil)
}

var errActive = errors.New("darkws: traffic resumed")

func (s *connection) writeFrame(ctx context.Context, data []byte, cmd *command, ping bool, sent *bool) error {
	// A canceled WebSocket write closes the shared socket. Only the connection
	// and send deadline own a write once it has acquired the gate.
	send, cancel := withTimeout(s.ctx, s.client.opts.SendTimeout, TimeoutSend)
	select {
	case s.writer <- struct{}{}:
	case <-ctx.Done():
		cancel()
		return context.Cause(ctx)
	case <-send.Done():
		cancel()
		return context.Cause(send)
	}
	if ctx.Err() != nil || send.Err() != nil {
		<-s.writer
		defer cancel()
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		return context.Cause(send)
	}
	// Traffic may have restarted the idle interval while the ping was queued.
	if ping && s.idleRemaining() > 0 {
		<-s.writer
		cancel()
		return errActive
	}
	if cmd != nil {
		s.mu.Lock()
		s.control = cmd
		s.mu.Unlock()
	}
	if sent != nil {
		*sent = true
	}
	done := make(chan error, 1)
	go func() {
		defer cancel()
		defer func() { <-s.writer }()
		err := s.ws.Write(send, websocket.MessageText, data)
		if err != nil {
			cause := transportError(err)
			if errors.Is(send.Err(), context.DeadlineExceeded) {
				cause = fmt.Errorf("%w: %w", ErrDisconnected, context.Cause(send))
			}
			s.fail(cause)
			err = context.Cause(s.ctx)
		} else {
			s.recordActivity()
			if !ping && s.client.opts.OnSend != nil {
				var meta struct{ Action, ID string }
				if cmd != nil {
					meta.Action = strings.TrimSuffix(cmd.kind, ":")
				} else if len(data) > 0 && data[0] == '{' {
					_ = json.Unmarshal(data, &meta)
				}
				c := s.client
				c.mu.Lock()
				c.observeLocked(func() { c.opts.OnSend(meta.Action, meta.ID) })
				c.mu.Unlock()
			}
		}
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		if cmd != nil {
			s.fail(context.Cause(ctx))
		}
		return context.Cause(ctx)
	}
}

func (s *connection) read() {
	for {
		typ, data, err := s.ws.Read(context.Background())
		if err != nil {
			if errors.Is(err, websocket.ErrMessageTooBig) {
				s.fail(&ConnectionError{cause: fmt.Errorf("%w: %w", ErrProtocol, websocket.ErrMessageTooBig), CloseStatus: int(websocket.StatusMessageTooBig)})
				return
			}
			s.fail(transportError(err))
			return
		}
		s.recordActivity()
		if s.client.opts.AnyMessagePong {
			select {
			case s.pong <- struct{}{}:
			default:
			}
		}
		if typ != websocket.MessageText || !utf8.Valid(data) || (!s.receive(data) && !s.client.opts.LenientProtocol) {
			code := websocket.StatusProtocolError
			if typ != websocket.MessageText {
				code = websocket.StatusUnsupportedData
			} else if !utf8.Valid(data) {
				code = websocket.StatusInvalidFramePayloadData
			}
			s.cancel(&ConnectionError{cause: ErrProtocol, CloseStatus: int(code)})
			s.ws.Close(code, "invalid DarkWS message")
			return
		}
	}
}

func (s *connection) receive(data []byte) bool {
	switch string(data) {
	case "pong":
		select {
		case s.pong <- struct{}{}:
		default:
		}
		return true
	case "auth:success", "auth:failed", "logout:success":
		return s.acknowledge(string(data))
	}
	var fields map[string]json.RawMessage
	if json.Unmarshal(data, &fields) != nil {
		return false
	}
	id, ok := stringField(fields["id"])
	if !ok {
		return false
	}
	if id == "@auth" {
		return true
	}
	payload := fields["data"]
	if id == "@" {
		action, ok := textField(fields["action"])
		if !ok || fields["error"] != nil {
			return false
		}
		c := s.client
		c.mu.Lock()
		defer c.mu.Unlock()
		if s.authenticating || s.ctx.Err() != nil {
			return true
		}
		c.metrics.notifications.Add(1)
		if c.opts.OnMessage != nil {
			data := bytes.Clone(payload)
			c.observeLocked(func() { c.opts.OnMessage(action, data) })
		}
		for sub := range c.subscriptions {
			if sub.action == action {
				select {
				case sub.queue <- bytes.Clone(payload):
				default:
					c.metrics.overflow.Add(1)
					sub.closeLocked(ErrSlowConsumer)
					c.reportLocked(ErrSlowConsumer)
				}
			}
		}
		return true
	}
	r := reply{data: payload}
	if raw := fields["error"]; raw != nil {
		code, ok := stringField(raw)
		if !ok {
			if !s.client.opts.LenientProtocol {
				return false
			}
			r.err = ErrProtocol
		} else {
			r.err = &ResponseError{Code: code, Data: payload}
		}
	}
	s.mu.Lock()
	ch := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	// A reply may outlive its request deadline.
	if ch != nil {
		ch <- r
	}
	return true
}

func textField(raw json.RawMessage) (string, bool) {
	v, ok := stringField(raw)
	return v, ok && strings.TrimSpace(v) != ""
}

func stringField(raw json.RawMessage) (string, bool) {
	var v string
	if len(raw) == 0 || raw[0] != '"' || json.Unmarshal(raw, &v) != nil {
		return "", false
	}
	return v, true
}

func (s *connection) command(parent context.Context, kind, token string, version uint64) error {
	if kind == "auth:" && (strings.TrimSpace(token) == "" || !utf8.ValidString(token)) {
		return ErrAuthentication
	}
	ctx := parent
	ctx, cancel := withTimeout(parent, s.client.opts.ControlTimeout, TimeoutControl)
	defer cancel()
	select {
	case s.commands <- struct{}{}:
		defer func() { <-s.commands }()
	case <-ctx.Done():
		return context.Cause(ctx)
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
	cmd := &command{kind: kind, version: version, result: make(chan error, 1)}
	if err := s.write(ctx, []byte(kind+token), cmd); err != nil {
		return err
	}
	select {
	case err := <-cmd.result:
		return err
	case <-ctx.Done():
		// Acknowledgements have no ID. Never reuse this socket after a timeout.
		s.fail(context.Cause(ctx))
		return context.Cause(ctx)
	case <-s.ctx.Done():
		return context.Cause(s.ctx)
	}
}

func (s *connection) acknowledge(message string) bool {
	s.mu.Lock()
	cmd := s.control
	if cmd == nil || (cmd.kind == "logout") != (message == "logout:success") {
		s.mu.Unlock()
		return true
	}
	s.control = nil
	s.mu.Unlock()
	if message == "auth:failed" {
		cmd.result <- ErrAuthentication
		return true
	}
	c := s.client
	c.mu.Lock()
	s.authenticating = false
	if s.ctx.Err() == nil && cmd.kind == "auth:" && cmd.version == c.authVersion {
		c.loggedOut = false
	}
	c.mu.Unlock()
	cmd.result <- nil
	return true
}

func (s *connection) recordActivity() {
	s.mu.Lock()
	s.lastActivity = time.Now()
	s.mu.Unlock()
}

func (s *connection) idleRemaining() time.Duration {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.client.opts.PingInterval - time.Since(s.lastActivity)
}

func (s *connection) heartbeat() {
	for {
		if remaining := s.idleRemaining(); remaining > 0 {
			select {
			case <-s.ctx.Done():
				return
			case <-time.After(remaining):
				continue
			}
		}
		select {
		case <-s.pong:
		default:
		}
		if err := s.writeFrame(s.ctx, []byte("ping"), nil, true, nil); err != nil {
			if err == errActive {
				continue
			}
			if s.ctx.Err() == nil {
				s.fail(err)
			}
			return
		}
		if s.client.opts.PongTimeout == NoTimeout {
			continue
		}
		select {
		case <-s.ctx.Done():
			return
		case <-s.pong:
		case <-time.After(s.client.opts.PongTimeout):
			s.fail(fmt.Errorf("%w: %w", ErrDisconnected, &TimeoutError{Stage: TimeoutPong}))
			return
		}
	}
}

var errAction = errors.New("darkws: expected a nonblank UTF-8 action")

func validAction(action string) bool {
	return strings.TrimSpace(action) != "" && utf8.ValidString(action)
}
