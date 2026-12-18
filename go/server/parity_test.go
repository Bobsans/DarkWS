package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/server"
	"github.com/coder/websocket"
)

func TestOriginBeforeAuthenticationAndAnonymousFallback(t *testing.T) {
	var calls atomic.Int32
	s := server.New(&server.Options{
		AcceptAnonymousOnUpgradeAuthenticationException: true,
		Authenticate: func(context.Context, *http.Request, string) (*server.Session, error) {
			calls.Add(1)
			return nil, errors.New("unavailable")
		},
	})
	endpoint := serve(t, s)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	dialOrigin := func(origin string) (*websocket.Conn, *http.Response, error) {
		return websocket.Dial(ctx, endpoint, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
	}
	for _, origin := range []string{"https://other.example", "null", "https://other.example@" + strings.TrimPrefix(endpoint, "ws://")} {
		if ws, resp, err := dialOrigin(origin); ws != nil || err == nil || resp == nil || resp.StatusCode != 403 || calls.Load() != 0 {
			t.Fatal(origin, resp, err)
		}
	}
	ws, _, err := dialOrigin("http://" + strings.TrimPrefix(endpoint, "ws://"))
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	send(t, ws, "ping")
	expect(t, ws, "pong")
	if calls.Load() != 1 || s.Stats().AuthenticationErrors != 1 {
		t.Fatal(s.Stats())
	}
}

func TestPayloadCodecAndDirectWrite(t *testing.T) {
	s := server.New(&server.Options{
		AllowedOrigins: []string{"https://APP.example"},
		UnmarshalPayload: func(data []byte, v any) error {
			if string(data) != "42" {
				return errors.New("bad payload")
			}
			return json.Unmarshal([]byte("43"), v)
		},
		MarshalPayload: func(v any) ([]byte, error) { return json.Marshal(map[string]any{"result": v}) },
	})
	server.Handle(s, "echo", func(ctx context.Context, n int) (int, error) {
		if err := s.SendText(ctx, server.ConnectionID(ctx), "hello"); err != nil {
			return 0, err
		}
		return n, s.Publish(ctx, server.Self(ctx), "event", n)
	}, server.AllowAnonymous)
	ws, _, err := websocket.Dial(t.Context(), serve(t, s), &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {"https://app.example"}}})
	if err != nil {
		t.Fatal(err)
	}
	defer ws.CloseNow()
	send(t, ws, `{"id":"a","action":"echo","data":42}`)
	expect(t, ws, "hello")
	expect(t, ws, `{"id":"@","action":"event","data":{"result":43}}`)
	expect(t, ws, `{"id":"a","data":{"result":43}}`)
	send(t, ws, `{"id":"b","action":"echo","data":1}`)
	expect(t, ws, `{"id":"b","error":"darkws:error:invalid-request"}`)
	if s.SendText(t.Context(), "missing", "hello") == nil || s.SendText(t.Context(), "missing", string([]byte{255})) == nil {
		t.Fatal("invalid send accepted")
	}
}

func TestConfiguredFanout(t *testing.T) {
	host := server.NewLocal(&server.Options{MaxConcurrentBroadcastSends: 2}, nil)
	s := host.Server()
	defer s.Close()
	var current, peak atomic.Int32
	gate := make(chan struct{})
	for range 8 {
		_, err := host.Open(nil, nil, func(ctx context.Context, _ []byte) error {
			n := current.Add(1)
			defer current.Add(-1)
			for prev := peak.Load(); n > prev; prev = peak.Load() {
				if peak.CompareAndSwap(prev, n) {
					break
				}
			}
			select {
			case <-gate:
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	done := make(chan error, 1)
	go func() { done <- s.Publish(t.Context(), server.All(), "a") }()
	deadline := time.Now().Add(3 * time.Second)
	for current.Load() < 2 && time.Now().Before(deadline) {
		time.Sleep(time.Millisecond)
	}
	close(gate)
	if err := <-done; err != nil || peak.Load() != 2 || s.Stats().Deliveries != 8 {
		t.Fatal(err, peak.Load(), s.Stats())
	}
}

func TestTransportPongsDoNotExtendApplicationIdle(t *testing.T) {
	s := server.New(&server.Options{KeepAliveInterval: 40 * time.Millisecond, KeepAliveTimeout: time.Second, ReceiveIdleTimeout: 300 * time.Millisecond})
	ws := dial(t, serve(t, s))
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	send(t, ws, "ping")
	expect(t, ws, "pong")
	if _, _, err := ws.Read(ctx); err == nil || ctx.Err() != nil {
		t.Fatalf("expected idle disconnect: %v", err)
	}
}
