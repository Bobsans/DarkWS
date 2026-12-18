package client

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestClientDiagnosticsAndRetryCounters(t *testing.T) {
	var logs bytes.Buffer
	drained := make(chan struct{})
	c, ws, _ := open(t, Options{
		DisableReconnect: true,
		Logger:           slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})),
		OnStateChanged: func(e StateChange) {
			if e.State == Closed {
				close(drained)
			}
		},
	})
	sub, _ := c.Subscribe("marker-event")
	result := callWith(t.Context(), c, "marker-request", RequestOptions{Timeout: 180 * time.Millisecond, TimeoutRetries: 1}, "marker-data")
	readCall(t, ws)
	second := readCall(t, ws)
	send(t, ws, `{"id":"@","action":"marker-event","data":"marker-private"}`)
	send(t, ws, fmt.Sprintf(`{"id":%s,"error":"marker-code","data":"marker-reason"}`, second["id"]))
	await(t, sub.C)
	var e *ResponseError
	if r := await(t, result); !errors.As(r.err, &e) {
		t.Fatal(r.err)
	}
	got := c.Stats()
	if got.Requests != 1 || got.Retries != 1 || got.ResponseTimeouts != 1 || got.RequestErrors != 1 || got.Notifications != 1 || got.Subscriptions != 1 || got.PendingRequests != 0 || got.ConnectionAttempts != 1 || got.Connections != 1 {
		t.Fatalf("%+v", got)
	}
	ws.Close(websocket.StatusGoingAway, "marker-close")
	await(t, c.Done())
	c.Close()
	await(t, drained)
	if got := c.Stats(); got.State != Closed || got.Subscriptions != 0 || got.BackgroundErrors != 1 {
		t.Fatal(got)
	}
	if strings.Contains(logs.String(), "marker-") {
		t.Fatal("client logged sensitive data")
	}
	for _, event := range []string{"darkws.client.state", "darkws.client.retry", "darkws.client.request_failed", "darkws.client.error", "close_status"} {
		if !strings.Contains(logs.String(), event) {
			t.Error("missing event", event)
		}
	}
}

func TestClientDiagnosticsHideProviderErrors(t *testing.T) {
	url, peers := peer(t)
	var logs bytes.Buffer
	closed := make(chan struct{})
	_, err := Dial(t.Context(), url+"?token=marker-url", &Options{
		Logger: slog.New(slog.NewTextHandler(&logs, nil)),
		Token:  func(context.Context) (string, error) { return "", errors.New("marker-secret") },
		OnStateChanged: func(e StateChange) {
			if e.State == Closed {
				close(closed)
			}
		},
	})
	if !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
	await(t, peers).CloseNow()
	await(t, closed)
	if strings.Contains(logs.String(), "marker-") || !strings.Contains(logs.String(), "authentication") {
		t.Fatal("unexpected auth diagnostics")
	}
}
