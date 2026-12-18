// Package server implements DarkWS WebSocket Protocol 1.0 as an HTTP handler.
package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"
)

// Session identifies an authenticated user. Groups select broadcast recipients.
// Value can hold immutable application-specific claims.
type Session struct {
	ID     string
	Groups []string
	Value  any
}

func (s *Session) clone() *Session {
	if s == nil {
		return nil
	}
	return &Session{ID: s.ID, Groups: slices.Clone(s.Groups), Value: s.Value}
}

// Options configures New. Zero values select the defaults.
type Options struct {
	// Logger receives structured diagnostics. Nil disables logging.
	Logger *slog.Logger
	// AcceptAnonymousOnUpgradeAuthenticationException permits a failed upgrade authenticator to yield an anonymous socket.
	AcceptAnonymousOnUpgradeAuthenticationException bool
	// MarshalPayload and UnmarshalPayload customize application JSON only.
	MarshalPayload              func(any) ([]byte, error)
	UnmarshalPayload            func([]byte, any) error
	MaxConcurrentBroadcastSends int           // per publication, default 32
	KeepAliveInterval           time.Duration // transport PING, default 30 seconds
	KeepAliveTimeout            time.Duration // transport PONG, default 30 seconds
	// Authenticate runs on upgrade and auth:. Return nil, nil for anonymous access.
	Authenticate                      func(context.Context, *http.Request, string) (*Session, error)
	AuthenticationQueryParameter      string // token
	KeepSessionOnFailedAuthentication bool
	EnableCompression                 bool
	InvalidRequestError               string
	InvalidActionError                string
	AuthorizationRequiredError        string
	RequestFailedError                string
	BusyError                         string
	// AllowedOrigins lists case-insensitive browser origins. By default only the request host is allowed.
	AllowedOrigins                     []string
	MaxMessageSizeBytes                int64         // 1 MiB
	MaxConcurrentRequestsPerConnection int           // 16
	RequestQueueTimeout                time.Duration // 5 seconds
	ReceiveIdleTimeout                 time.Duration // 2 minutes
	SendTimeout                        time.Duration // 30 seconds
	BroadcastSendTimeout               time.Duration // 10 seconds
	ShutdownTimeout                    time.Duration // 10 seconds for shutdown and connection cleanup
}

// Server routes requests and broadcasts across local and backplane connections.
type Server struct {
	local         *LocalServer
	metrics       counters
	opts          Options
	mu            sync.RWMutex
	actions       map[string]action
	pipeline      pipeline
	hooks         []ConnectionHooks
	connections   map[string]*connection
	allRecipients atomic.Pointer[[]*connection]
	sessions      connectionIndex
	groups        connectionIndex
	backplane     MessageBackplane
	subscription  io.Closer
	attaching     bool
	closed        bool
	stopping      context.Context
	stop          context.CancelFunc
	forced        context.Context
	force         context.CancelFunc
	stopped       chan struct{}
	workers       sync.WaitGroup
	release       sync.Once
	releaseErr    error
}

// New creates a server. Invalid configuration panics during setup.
func New(options *Options) *Server {
	var o Options
	if options != nil {
		o = *options
	}
	o.AllowedOrigins = slices.Clone(o.AllowedOrigins)
	if o.AuthenticationQueryParameter == "" {
		o.AuthenticationQueryParameter = "token"
	}
	if strings.TrimSpace(o.AuthenticationQueryParameter) == "" {
		panic("darkws: empty query parameter")
	}
	if o.MaxConcurrentBroadcastSends == 0 {
		o.MaxConcurrentBroadcastSends = 32
	}
	if o.MaxConcurrentBroadcastSends < 0 {
		panic("darkws: invalid broadcast limit")
	}
	if o.MaxMessageSizeBytes == 0 {
		o.MaxMessageSizeBytes = 1 << 20
	}
	if o.MaxConcurrentRequestsPerConnection == 0 {
		o.MaxConcurrentRequestsPerConnection = 16
	}
	if o.MaxMessageSizeBytes < 0 || o.MaxConcurrentRequestsPerConnection < 0 || o.MaxConcurrentRequestsPerConnection > math.MaxInt32-4 {
		panic("darkws: invalid server limit")
	}
	for field, code := range map[*string]string{
		&o.InvalidRequestError: InvalidRequest, &o.InvalidActionError: InvalidAction,
		&o.AuthorizationRequiredError: AuthorizationRequired, &o.RequestFailedError: RequestFailed,
		&o.BusyError: Busy,
	} {
		if *field == "" {
			*field = code
		}
		if strings.TrimSpace(*field) == "" {
			panic("darkws: empty error code")
		}
	}
	for field, value := range map[*time.Duration]time.Duration{
		&o.KeepAliveInterval: 30 * time.Second, &o.KeepAliveTimeout: 30 * time.Second,
		&o.RequestQueueTimeout: 5 * time.Second, &o.ReceiveIdleTimeout: 2 * time.Minute,
		&o.SendTimeout: 30 * time.Second, &o.BroadcastSendTimeout: 10 * time.Second,
		&o.ShutdownTimeout: 10 * time.Second,
	} {
		if *field < 0 || *field > time.Duration(math.MaxUint32-1)*time.Millisecond {
			panic("darkws: invalid timeout")
		}
		if *field == 0 {
			*field = value
		}
	}
	stopping, stop := context.WithCancel(context.Background())
	forced, force := context.WithCancel(context.Background())
	return &Server{opts: o, actions: make(map[string]action), connections: make(map[string]*connection),
		stopping: stopping, stop: stop, stopped: make(chan struct{}),
		forced: forced, force: force,
		sessions: make(connectionIndex), groups: make(connectionIndex)}
}

func (s *Server) authenticate(ctx context.Context, r *http.Request, token string) (result *Session, err error) {
	if s.opts.Authenticate == nil {
		return nil, nil
	}
	defer func() {
		if recover() != nil {
			result = nil
			err = errors.New("darkws: authenticator failed")
		}
		if err != nil && ctx.Err() == nil {
			s.metrics.authErrors.Add(1)
			s.log(slog.LevelError, "darkws.authentication.failed")
		}
	}()
	session, err := s.opts.Authenticate(ctx, r, token)
	if err != nil {
		return nil, err
	}
	if session != nil && strings.TrimSpace(session.ID) == "" {
		return nil, errors.New("darkws: empty session id")
	}
	return session.clone(), nil
}

// Check the origin before authentication, including when no list was supplied.
func (s *Server) allowsOrigin(r *http.Request) bool {
	origins := r.Header.Values("Origin")
	if len(origins) == 0 {
		return true
	}
	if len(origins) != 1 {
		return false
	}
	origin := origins[0]
	u, err := url.Parse(origin)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || !strings.EqualFold(origin, u.Scheme+"://"+u.Host) {
		return false
	}
	if len(s.opts.AllowedOrigins) == 0 {
		return strings.EqualFold(u.Host, r.Host)
	}
	return slices.ContainsFunc(s.opts.AllowedOrigins, func(item string) bool { return strings.EqualFold(item, origin) })
}

// ServeHTTP upgrades a WebSocket and serves it until disconnection.
func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mu.Lock()
	if s.closed || s.local != nil {
		s.mu.Unlock()
		http.Error(w, "server closed", http.StatusServiceUnavailable)
		return
	}
	s.workers.Add(1)
	s.mu.Unlock()
	defer s.workers.Done()
	if r.Method != http.MethodGet || !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		http.Error(w, "expected WebSocket upgrade", http.StatusBadRequest)
		return
	}
	var accept websocket.AcceptOptions
	if s.opts.EnableCompression {
		accept.CompressionMode = websocket.CompressionNoContextTakeover
	}
	if !s.allowsOrigin(r) {
		http.Error(w, "origin denied", http.StatusForbidden)
		return
	}
	// The check above replaces the library's post-authentication origin check.
	accept.InsecureSkipVerify = true
	authCtx, cancelAuth := context.WithCancel(r.Context())
	stopAuth := context.AfterFunc(s.stopping, cancelAuth)
	session, err := s.authenticate(authCtx, r.WithContext(authCtx), r.URL.Query().Get(s.opts.AuthenticationQueryParameter))
	stopAuth()
	cancelAuth()
	if s.stopping.Err() != nil {
		http.Error(w, "server closed", http.StatusServiceUnavailable)
		return
	}
	if err != nil && !s.opts.AcceptAnonymousOnUpgradeAuthenticationException {
		http.Error(w, "authentication failed", http.StatusUnauthorized)
		return
	}
	ws, err := websocket.Accept(w, r, &accept)
	if err != nil {
		return
	}
	defer ws.CloseNow()
	ws.SetReadLimit(s.opts.MaxMessageSizeBytes)
	c, err := s.register(r, session, ws, nil)
	if err != nil {
		return
	}
	defer c.cleanup()
	c.serve(r.WithContext(c.ctx))
}

func (s *Server) register(r *http.Request, session *Session, ws *websocket.Conn, sink func(context.Context, []byte) error) (*connection, error) {
	ctx, cancel := context.WithCancel(context.WithoutCancel(r.Context()))
	var id [16]byte
	rand.Read(id[:])
	c := &connection{server: s, ws: ws, sink: sink, id: hex.EncodeToString(id[:]), ctx: ctx, cancel: cancel,
		writer: make(chan struct{}, 1), drain: make(chan struct{}), idle: make(chan struct{}), done: make(chan struct{})}
	// The dispatcher holds one reference until no more actions can start.
	c.pending.Store(1)
	c.upgrade = r.Clone(ctx)
	c.upgrade.Body = http.NoBody
	c.upgrade.GetBody = nil
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		cancel()
		return nil, http.ErrServerClosed
	}
	if ws != nil {
		c.hooks = s.hooks
	} else {
		s.workers.Add(1)
	}
	s.connections[c.id] = c
	s.allRecipients.Store(nil)
	s.metrics.opened.Add(1)
	s.replaceSessionLocked(c, session)
	s.mu.Unlock()
	s.log(slog.LevelDebug, "darkws.connection.opened", slog.String("connection_id", c.id))
	return c, nil
}

// Disconnect aborts one connection and cancels its action contexts.
func (s *Server) Disconnect(id string) {
	s.mu.RLock()
	c := s.connections[id]
	s.mu.RUnlock()
	if c != nil {
		c.abort()
	}
}
