package server

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLocalIsolationAndInvalidMessages(t *testing.T) {
	ctx := t.Context()
	h := NewLocal(nil, nil)
	s := h.Server()
	defer s.Close()
	response := httptest.NewRecorder()
	s.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if response.Code != http.StatusServiceUnavailable {
		t.Fatal(response.Code)
	}
	if err := s.UseBackplane(ctx, new(loopback)); err == nil {
		t.Fatal("local host attached external transport")
	}
	if _, err := h.Open(nil, nil, nil); err == nil {
		t.Fatal("missing sink accepted")
	}
	var writes int
	sink := func(context.Context, []byte) error { writes++; return nil }
	if _, err := h.Open(&Session{}, nil, sink); err == nil {
		t.Fatal("blank session accepted")
	}
	c, err := h.Open(nil, nil, sink)
	if err != nil {
		t.Fatal(err)
	}
	if !c.IsOpen() || c.ID() == "" {
		t.Fatal("connection not registered")
	}
	if msg, err := c.Invoke(ctx, []byte("{")); msg != nil || err != nil || writes != 0 {
		t.Fatal("invalid JSON returned a response")
	}
	for _, input := range []string{`{"id":"4","action":"unknown"}`, `{"id":"@","action":"test"}`} {
		if msg, err := c.Invoke(ctx, []byte(input)); err != nil || msg == nil {
			t.Fatal(err)
		}
	}
	if writes != 2 {
		t.Fatal(writes)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := c.Invoke(ctx, nil); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := h.Open(nil, nil, sink); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func TestLocalScopeAndCancellation(t *testing.T) {
	h := NewLocal(nil, nil)
	s := h.Server()
	defer s.Close()
	c, err := h.Open(&Session{ID: "test"}, nil, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	scope, release := c.Scope(t.Context())
	if ConnectionID(scope) != c.ID() || SessionFromContext(scope).ID != "test" {
		t.Fatal("scope mismatch")
	}
	release()
	if _, err := c.Invoke(scope, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	s.Disconnect(c.ID())
	closed, stop := c.Scope(t.Context())
	defer stop()
	select {
	case <-closed.Done():
	case <-time.After(time.Second):
		t.Fatal("scope not canceled")
	}
	if err := s.Shutdown(t.Context()); err != nil {
		t.Fatal(err)
	}
}
