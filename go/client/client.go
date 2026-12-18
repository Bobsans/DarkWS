// Package client implements DarkWS WebSocket Protocol 1.0.
package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

var (
	ErrClosed         = errors.New("darkws: client closed")
	ErrDisconnected   = errors.New("darkws: connection lost")
	ErrAuthentication = errors.New("darkws: authentication failed")
	ErrConfiguration  = errors.New("darkws: connection configuration failed")
	ErrProtocol       = errors.New("darkws: invalid server message")
	ErrNoData         = errors.New("darkws: response omitted data")
	ErrBusy           = errors.New("darkws: too many pending requests")
	ErrSlowConsumer   = errors.New("darkws: subscription queue full")
)

// Options configures Dial. Zero values select the defaults.
type Options struct {
	// Logger receives structured diagnostics. Nil disables logging.
	Logger     *slog.Logger
	Header     http.Header
	HTTPClient *http.Client
	// OnMessage observes broadcasts. OnSend receives the action and id, never credentials.
	OnMessage func(action string, data json.RawMessage)
	OnSend    func(action, id string)
	// AllowAnonymous permits a missing token. Restoration failures reject queued
	// work before making the connection available for subsequent calls.
	AllowAnonymous bool
	// LenientProtocol ignores malformed JSON text. Size and frame limits still apply.
	LenientProtocol bool
	// AnyMessagePong accepts any inbound message as proof of liveness.
	AnyMessagePong bool
	// Observers run sequentially outside the transport locks. Keep them short.
	OnStateChanged func(StateChange)
	OnError        func(error)
	// Query supplies additional URL parameters for every socket upgrade.
	Query func(context.Context) (url.Values, error)
	// RequestOptions is evaluated once per logical Call or Request.
	RequestOptions func(action string) RequestOptions
	// Token runs on every connection before queued calls are sent.
	// It must respect cancellation. Logout suppresses it until a successful login.
	Token              func(context.Context) (string, error)
	DisableReconnect   bool
	DisableHeartbeat   bool
	ReconnectDelay     time.Duration // initial delay, default 1s
	ConnectTimeout     time.Duration // 30s
	SendTimeout        time.Duration // 30s including waiting for the writer
	CloseTimeout       time.Duration // 5s
	RequestTimeout     time.Duration // 60s after a successful send, NoTimeout disables it
	ControlTimeout     time.Duration // 30s
	PingInterval       time.Duration // 30s
	PongTimeout        time.Duration // 30s
	MaxMessageBytes    int64         // 1 MiB, -1 disables the read limit
	MaxPending         int           // 256
	SubscriptionBuffer int           // 256 per subscription
}

func (o *Options) defaults() error {
	for field, value := range map[*time.Duration]time.Duration{
		&o.ReconnectDelay: time.Second, &o.ConnectTimeout: 30 * time.Second,
		&o.SendTimeout:    30 * time.Second,
		&o.CloseTimeout:   5 * time.Second,
		&o.RequestTimeout: time.Minute, &o.ControlTimeout: 30 * time.Second,
		&o.PingInterval: 30 * time.Second, &o.PongTimeout: 30 * time.Second,
	} {
		optional := field == &o.RequestTimeout || field == &o.ControlTimeout || field == &o.PongTimeout || field == &o.SendTimeout
		if *field < 0 && !(optional && *field == NoTimeout) {
			return errors.New("darkws: negative duration")
		}
		if *field == 0 {
			*field = value
		}
	}
	if o.MaxMessageBytes < -1 || o.MaxPending < 0 || o.SubscriptionBuffer < 0 {
		return errors.New("darkws: negative limit")
	}
	if o.MaxMessageBytes == 0 {
		o.MaxMessageBytes = 1 << 20
	}
	if o.MaxPending == 0 {
		o.MaxPending = 256
	}
	if o.SubscriptionBuffer == 0 {
		o.SubscriptionBuffer = 256
	}
	o.Header = o.Header.Clone()
	return nil
}

// Client is safe for concurrent calls. Use Close to release it.
type Client struct {
	metrics         counters
	endpoint        string
	opts            Options
	next            atomic.Uint64
	slots           chan struct{}
	mu              sync.Mutex
	cycle           *cycle
	requestBoundary chan struct{}
	state           State
	events          []func()
	dispatching     bool
	queuedErrors    int
	queuedObservers int
	loggedOut       bool
	authVersion     uint64
	subscriptions   map[*Subscription]struct{}
}

// New validates configuration. Connect or the first call opens the socket.
func New(endpoint string, options *Options) (*Client, error) {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "ws" && u.Scheme != "wss") || u.Hostname() == "" || u.Fragment != "" {
		return nil, errors.New("darkws: expected a ws:// or wss:// endpoint")
	}
	var opts Options
	if options != nil {
		opts = *options
	}
	if err := opts.defaults(); err != nil {
		return nil, err
	}
	return &Client{
		endpoint: endpoint, opts: opts, cycle: newCycle(), state: Disconnected,
		requestBoundary: make(chan struct{}),
		slots:           make(chan struct{}, opts.MaxPending), subscriptions: make(map[*Subscription]struct{}),
	}, nil
}

// Dial is New followed by Connect. The caller's deadline governs initial setup.
func Dial(ctx context.Context, endpoint string, options *Options) (*Client, error) {
	c, err := New(endpoint, options)
	if err != nil {
		return nil, err
	}
	if err = c.Connect(ctx); err != nil {
		c.Close()
		return nil, err
	}
	return c, nil
}

func (c *Client) open(parent context.Context, cycle *cycle) (*connection, error) {
	c.metrics.attempts.Add(1)
	ctx, cancel := withTimeout(parent, c.opts.ConnectTimeout, TimeoutConnection)
	defer cancel()
	endpoint := c.endpoint
	if c.opts.Query != nil {
		values, err := c.opts.Query(ctx)
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if err != nil {
			return nil, ErrConfiguration
		}
		if extra := values.Encode(); extra != "" {
			u, _ := url.Parse(endpoint) // validated by New
			if u.RawQuery != "" {
				u.RawQuery += "&"
			}
			u.RawQuery += extra
			endpoint = u.String()
		}
	}
	ws, response, err := websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPClient: c.opts.HTTPClient, HTTPHeader: c.opts.Header})
	if err != nil {
		// Transport errors can include the full URL, headers or query credentials.
		if ctx.Err() != nil {
			return nil, context.Cause(ctx)
		}
		if response != nil {
			kind := ErrDisconnected
			if response.StatusCode == http.StatusUnauthorized || response.StatusCode == http.StatusForbidden {
				kind = ErrAuthentication
			}
			return nil, &ConnectionError{cause: kind, HTTPStatus: response.StatusCode}
		}
		return nil, &ConnectionError{cause: ErrDisconnected}
	}
	ws.SetReadLimit(c.opts.MaxMessageBytes)
	conn := newConnection(c, ws, cycle.ctx)
	c.mu.Lock()
	restore := c.opts.Token != nil && !c.loggedOut
	version := c.authVersion
	c.mu.Unlock()
	conn.authenticating = restore
	go conn.read()
	if restore {
		stopProvider := context.AfterFunc(conn.ctx, cancel)
		token, err := c.opts.Token(ctx)
		stopProvider()
		// Logout may have been accepted while the provider was acquiring a token.
		c.mu.Lock()
		suppressed := c.loggedOut
		if suppressed {
			conn.authenticating = false
		}
		c.mu.Unlock()
		switch {
		case conn.ctx.Err() != nil:
			err = context.Cause(conn.ctx)
		case ctx.Err() != nil:
			err = context.Cause(ctx)
		case suppressed:
			err = nil
		case err != nil:
			err = fmt.Errorf("%w: token provider failed", ErrAuthentication)
		case c.opts.AllowAnonymous && strings.TrimSpace(token) == "":
			c.mu.Lock()
			conn.authenticating = false
			c.mu.Unlock()
		default:
			err = conn.command(ctx, "auth:", token, version)
		}
		if c.opts.AllowAnonymous && errors.Is(err, ErrAuthentication) && conn.ctx.Err() == nil {
			c.mu.Lock()
			conn.authenticating = false
			conn.restoreError = err
			c.mu.Unlock()
			err = nil
		}
		if err != nil {
			conn.fail(err)
			return nil, err
		}
	}
	if err := context.Cause(ctx); err != nil {
		conn.fail(err)
		return nil, err
	}
	return conn, nil
}

// PendingRequestCount includes queued calls and manual session commands.
func (c *Client) PendingRequestCount() int { return len(c.slots) }

// Subscribe queues broadcasts for one exact action in receive order.
func (c *Client) Subscribe(action string) (*Subscription, error) {
	if !validAction(action) {
		return nil, errAction
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.state == Closed {
		return nil, ErrClosed
	}
	ch := make(chan json.RawMessage, c.opts.SubscriptionBuffer)
	s := &Subscription{C: ch, queue: ch, client: c, action: action, done: make(chan struct{})}
	c.subscriptions[s] = struct{}{}
	return s, nil
}

// Subscription survives reconnects. A full buffer ends just this subscription.
type Subscription struct {
	C      <-chan json.RawMessage
	queue  chan json.RawMessage
	done   chan struct{}
	client *Client
	action string
	err    error
}

// Close unsubscribes and closes C. Already buffered messages remain readable.
func (s *Subscription) Close() {
	s.client.mu.Lock()
	defer s.client.mu.Unlock()
	s.closeLocked(nil)
}

func (s *Subscription) closeLocked(err error) {
	if _, ok := s.client.subscriptions[s]; ok {
		delete(s.client.subscriptions, s)
		s.err = err
		close(s.done)
		close(s.queue)
	}
}

// Err reports why delivery stopped. Explicit unsubscription leaves it nil.
func (s *Subscription) Err() error {
	s.client.mu.Lock()
	defer s.client.mu.Unlock()
	return s.err
}
