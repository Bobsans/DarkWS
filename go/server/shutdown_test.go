package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func openForShutdown(t *testing.T, s *Server) (*websocket.Conn, *connection, string) {
	t.Helper()
	registered := make(chan string, 1)
	s.AddConnectionHooks(ConnectionHooks{OnOpen: func(ctx context.Context) error { registered <- ConnectionID(ctx); return nil }})
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	t.Cleanup(func() { s.Close() })
	url := "ws" + strings.TrimPrefix(ts.URL, "http")
	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	select {
	case id := <-registered:
		s.mu.RLock()
		c := s.connections[id]
		s.mu.RUnlock()
		return ws, c, url
	case <-ctx.Done():
		t.Fatal(ctx.Err())
		panic("unreachable")
	}
}

func awaitSignal(t *testing.T, ch <-chan struct{}) {
	t.Helper()
	select {
	case <-ch:
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for signal")
	}
}

func assertShutdownResult(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(4 * time.Second):
		t.Fatal("shutdown hung")
	}
}

func TestShutdownDrainsRepliesThenHooks(t *testing.T) {
	s := New(nil)
	entered, release := make(chan struct{}), make(chan struct{})
	closing, finish := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	Handle(s, "work", func(ctx context.Context, _ NoData) (int, error) {
		if calls.Add(1) != 1 {
			return 0, errors.New("late request")
		}
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
		return 42, s.Publish(ctx, Self(ctx), "finished")
	}, AllowAnonymous)
	s.AddConnectionHooks(ConnectionHooks{OnClose: func(ctx context.Context) error {
		close(closing)
		select {
		case <-finish:
		case <-ctx.Done():
		}
		return nil
	}})
	ws, c, url := openForShutdown(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	request := []byte(`{"id":"1","action":"work"}`)
	if err := ws.Write(ctx, websocket.MessageText, request); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered)
	stopped := make(chan error, 2)
	go func() { stopped <- s.Shutdown(ctx) }()
	awaitSignal(t, c.drain)
	go func() { stopped <- s.Shutdown(ctx) }()
	if err := s.Publish(ctx, All(), "late"); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	extra, response, err := websocket.Dial(ctx, url, nil)
	if extra != nil {
		extra.CloseNow()
	}
	if err == nil || response == nil || response.StatusCode != 503 {
		t.Fatalf("upgrade accepted: %v", err)
	}
	if err := ws.Write(ctx, websocket.MessageText, request); err != nil {
		t.Fatal(err)
	}
	close(release)
	for _, want := range []string{`{"id":"@","action":"finished"}`, `{"id":"1","data":42}`} {
		_, data, err := ws.Read(ctx)
		if err != nil || string(data) != want {
			t.Fatalf("got %s, %v, want %s", data, err, want)
		}
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusGoingAway {
		t.Fatalf("expected close 1001, got %v", err)
	}
	awaitSignal(t, closing)
	if len(s.Connections().GetAll()) != 0 || calls.Load() != 1 {
		t.Fatal("unexpected admission or stale registry")
	}
	select {
	case <-stopped:
		t.Fatal("shutdown returned before hooks")
	default:
	}
	close(finish)
	assertShutdownResult(t, stopped)
	assertShutdownResult(t, stopped)
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
}

func TestShutdownDeadlineCancelsActions(t *testing.T) {
	s := New(nil)
	entered, canceled := make(chan struct{}), make(chan struct{})
	Handle(s, "block", func(ctx context.Context, _ NoData) (int, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		return 0, ctx.Err()
	}, AllowAnonymous)
	ws, c, _ := openForShutdown(t, s)
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(`{"id":"1","action":"block"}`)); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	if err := s.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected deadline, got %v", err)
	}
	awaitSignal(t, canceled)
	awaitSignal(t, c.done)
	awaitSignal(t, s.stopped)
}

func TestCloseConnectionAndForcedClose(t *testing.T) {
	s := New(nil)
	ws, c, _ := openForShutdown(t, s)
	ws.CloseRead(t.Context())
	if err := s.CloseConnection(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	if err := s.CloseConnection(t.Context(), c.id); err != nil {
		t.Fatal(err)
	}
	if len(s.Connections().GetAll()) != 0 {
		t.Fatal("still registered")
	}
	// A new connection can still open on the same server.
	other, next, _ := openForShutdown(t, s)
	defer other.CloseNow()
	stopped := make(chan error, 1)
	go func() { stopped <- s.Shutdown(t.Context()) }()
	awaitSignal(t, next.drain)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	assertShutdownResult(t, stopped)
}

func TestShutdownCancelsPendingUpgrade(t *testing.T) {
	entered := make(chan struct{})
	s := New(&Options{Authenticate: func(ctx context.Context, _ *http.Request, _ string) (*Session, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}})
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer s.Close()
	response := make(chan int, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	go func() {
		ws, r, _ := websocket.Dial(ctx, "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
		if ws != nil {
			ws.CloseNow()
		}
		if r != nil {
			response <- r.StatusCode
		} else {
			response <- 0
		}
	}()
	awaitSignal(t, entered)
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	select {
	case status := <-response:
		if status != 503 {
			t.Fatal(status)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
}

func TestShutdownDeadlineInterruptsCloseHook(t *testing.T) {
	s := New(nil)
	hook := make(chan struct{})
	exited := make(chan struct{})
	s.AddConnectionHooks(ConnectionHooks{OnClose: func(ctx context.Context) error {
		close(hook)
		<-ctx.Done()
		close(exited)
		return nil
	}})
	ws, _, _ := openForShutdown(t, s)
	ws.CloseRead(t.Context())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stopped := make(chan error, 1)
	go func() { stopped <- s.Shutdown(ctx) }()
	awaitSignal(t, hook)
	cancel()
	if err := <-stopped; !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	awaitSignal(t, exited)
	awaitSignal(t, s.stopped)
}

func TestActionCanGracefullyCloseItsOwnConnection(t *testing.T) {
	s := New(nil)
	Handle(s, "bye", func(ctx context.Context, _ NoData) (int, error) {
		return 42, s.CloseConnection(ctx, ConnectionID(ctx))
	}, AllowAnonymous)
	ws, c, _ := openForShutdown(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(`{"id":"bye","action":"bye"}`)); err != nil {
		t.Fatal(err)
	}
	if _, reply, err := ws.Read(ctx); err != nil || string(reply) != `{"id":"bye","data":42}` {
		t.Fatalf("response %s, %v", reply, err)
	}
	if _, _, err := ws.Read(ctx); websocket.CloseStatus(err) != websocket.StatusNormalClosure {
		t.Fatal(err)
	}
	awaitSignal(t, c.done)
}

func TestShutdownWaitsForHandlersAfterTransportLoss(t *testing.T) {
	s := New(nil)
	entered, canceled, finish := make(chan struct{}), make(chan struct{}), make(chan struct{})
	Handle(s, "work", func(ctx context.Context, _ NoData) (int, error) {
		close(entered)
		<-ctx.Done()
		close(canceled)
		<-finish
		return 0, ctx.Err()
	}, AllowAnonymous)
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer s.Close()
	ws, _, err := websocket.Dial(t.Context(), "ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := ws.Write(t.Context(), websocket.MessageText, []byte(`{"id":"test","action":"work"}`)); err != nil {
		t.Fatal(err)
	}
	awaitSignal(t, entered)
	ws.CloseNow()
	awaitSignal(t, canceled)
	ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer cancel()
	err = s.Shutdown(ctx)
	close(finish)
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("shutdown missed detached handler: %v", err)
	}
	awaitSignal(t, s.stopped)
}
