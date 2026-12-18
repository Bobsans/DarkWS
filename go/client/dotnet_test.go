package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/client"
	"github.com/Bobsans/DarkWS/go/v5/internal/interop"
)

// The .NET fixture starts Kestrel on a private ephemeral port for each target framework.
func TestDotNetServer(t *testing.T) {
	endpoint := os.Getenv("DARKWS_TEST_ENDPOINT")
	if endpoint == "" {
		t.Skip("run DarkWS.Client.Test/GoClientTests to launch Kestrel")
	}
	checkServer(t, endpoint)
}

func TestGoServer(t *testing.T) {
	s := interop.New()
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer s.Close()
	endpoint := "ws" + strings.TrimPrefix(ts.URL, "http") + "/ws"
	checkServer(t, endpoint)
	c, err := client.Dial(t.Context(), endpoint+"?token=valid", nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.Call(t.Context(), "private:publish", -7)
	var blocked *client.ResponseError
	if !errors.As(err, &blocked) || blocked.Code != "test:positive-required" || string(blocked.Data) != "-7" {
		t.Fatalf("action filter failure: %v", err)
	}
}

func checkServer(t *testing.T, endpoint string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	c, err := client.Dial(ctx, endpoint, &client.Options{DisableReconnect: true, PingInterval: 100 * time.Millisecond, PongTimeout: 2 * time.Second})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	type Item struct {
		Name string `json:"name"`
		N    int    `json:"n"`
	}
	want := Item{"Привет ⚡", 42}
	got, err := client.Request[Item](ctx, c, "echo:value", want)
	if err != nil || got != want {
		t.Fatalf("echo: %+v, %v", got, err)
	}
	if raw, err := c.Call(ctx, "echo:empty"); err != nil || raw != nil {
		t.Fatalf("empty: %s %v", raw, err)
	}
	if raw, err := c.Call(ctx, "echo:value", nil); err != nil || string(raw) != "null" {
		t.Fatalf("null: %s %v", raw, err)
	}
	checkError := func(action, code, data string) {
		t.Helper()
		_, err := c.Call(ctx, action)
		var e *client.ResponseError
		if !errors.As(err, &e) || e.Code != code || string(e.Data) != data {
			t.Fatalf("%s: %#v", action, err)
		}
	}
	checkError("echo:error", "test:rejected", "7")
	checkError("unknown", "darkws:error:invalid-action", "")
	checkError("private:value", "darkws:error:authorization-required", "")
	if err := c.Authenticate(ctx, "bad"); !errors.Is(err, client.ErrAuthentication) {
		t.Fatalf("bad token: %v", err)
	}
	if err := c.Authenticate(ctx, "valid"); err != nil {
		t.Fatal(err)
	}
	if n, err := client.Request[int](ctx, c, "private:value"); err != nil || n != 123 {
		t.Fatalf("private: %d %v", n, err)
	}
	if err := c.Logout(ctx); err != nil {
		t.Fatal(err)
	}
	checkError("private:value", "darkws:error:authorization-required", "")

	sub, err := c.Subscribe("changed")
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	type change struct{ Value int }
	typed, err := client.Subscribe[change](c, "changed")
	if err != nil {
		t.Fatal(err)
	}
	defer typed.Close()
	if err := c.SendAction(ctx, "echo:notify"); err != nil {
		t.Fatal(err)
	}
	checkTyped := func() {
		t.Helper()
		select {
		case item, ok := <-typed.C:
			if !ok || item.Value != 11 {
				t.Fatalf("typed notification: %+v, %v", item, typed.Err())
			}
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	checkTyped()
	select {
	case msg := <-sub.C:
		var value struct{ Value int }
		if json.Unmarshal(msg, &value) != nil || value.Value != 11 {
			t.Fatalf("notification: %s", msg)
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	results := make(chan error, 24)
	for i := range cap(results) {
		go func() {
			n, err := client.Request[int](ctx, c, "echo:value", i)
			if err == nil && n != i {
				err = fmt.Errorf("response mismatch: got %d for %d", n, i)
			}
			results <- err
		}()
	}
	for range cap(results) {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}

	if err := c.Disconnect(ctx); err != nil || c.State() != client.Disconnected {
		t.Fatalf("disconnect: state=%s, err=%v", c.State(), err)
	}
	if err := c.Reconnect(ctx); err != nil || c.State() != client.Connected {
		t.Fatalf("reconnect: state=%s, err=%v", c.State(), err)
	}
	if _, err := c.Call(ctx, "echo:notify"); err != nil {
		t.Fatal(err)
	}
	checkTyped()
	select {
	case data, ok := <-sub.C:
		var notification struct{ Value int }
		if !ok || json.Unmarshal(data, &notification) != nil || notification.Value != 11 {
			t.Fatalf("subscription after reconnect: %s (%v)", data, sub.Err())
		}
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}

	var upgrades atomic.Int32
	retrying, err := client.New(endpoint, &client.Options{
		DisableReconnect: true,
		Query: func(context.Context) (url.Values, error) {
			if upgrades.Add(1) == 1 {
				return nil, nil
			}
			return url.Values{"token": {"valid"}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer retrying.Close()
	n, err := client.RequestWithOptions[int](ctx, retrying, "echo:recover", client.RequestOptions{ConnectionClosedRetries: 1})
	if err != nil || n != 42 || upgrades.Load() != 2 {
		t.Fatalf("recovery: result=%d, upgrades=%d, err=%v", n, upgrades.Load(), err)
	}

	for _, viaQuery := range []bool{false, true} {
		url := endpoint
		opts := &client.Options{ReconnectDelay: 10 * time.Millisecond}
		if viaQuery {
			url += "?token=valid"
		} else {
			opts.Token = func(context.Context) (string, error) { return "valid", nil }
		}
		authenticated, err := client.Dial(ctx, url, opts)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := authenticated.Call(ctx, "echo:disconnect"); !errors.Is(err, client.ErrDisconnected) {
			authenticated.Close()
			t.Fatalf("expected transport loss, got %v", err)
		}
		n, err := client.Request[int](ctx, authenticated, "private:value")
		authenticated.Close()
		if err != nil || n != 123 {
			t.Fatalf("automatic auth (query=%v): %d %v", viaQuery, n, err)
		}
	}
}
