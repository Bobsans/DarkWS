package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func callWith(ctx context.Context, c *Client, action string, opt RequestOptions, args ...any) <-chan reply {
	result := make(chan reply, 1)
	go func() { data, err := c.CallWithOptions(ctx, action, opt, args...); result <- reply{data, err} }()
	return result
}

func TestActionDefaultsMergeOnceAndKeepOneSlot(t *testing.T) {
	var calls atomic.Int32
	c, ws, _ := open(t, Options{MaxPending: 1, RequestOptions: func(action string) RequestOptions {
		if action != "read" {
			t.Errorf("unexpected policy for %s", action)
		}
		calls.Add(1)
		return RequestOptions{Timeout: time.Minute, TimeoutRetries: 1, RetryJitter: time.Millisecond}
	}})
	result := callWith(t.Context(), c, "read", RequestOptions{Timeout: 200 * time.Millisecond}, nil)
	first := readCall(t, ws)
	second := readCall(t, ws)
	if string(first["id"]) == string(second["id"]) || string(first["data"]) != "null" || string(second["data"]) != "null" {
		t.Fatal("invalid replay envelope")
	}
	if c.PendingRequestCount() != 1 {
		t.Fatal("logical call lost its slot")
	}
	if _, err := c.Call(t.Context(), "full"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":0}`, first["id"]))
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":42}`, second["id"]))
	if r := await(t, result); r.err != nil || string(r.data) != "42" {
		t.Fatal(r)
	}
	if calls.Load() != 1 || c.PendingRequestCount() != 0 {
		t.Fatal("wrong policy or slot count")
	}
}

func TestRetryBudgetsAreIndependent(t *testing.T) {
	for _, automatic := range []bool{false, true} {
		t.Run(strconv.FormatBool(automatic), func(t *testing.T) {
			c, first, sockets := open(t, Options{DisableReconnect: !automatic, ReconnectDelay: time.Millisecond})
			result := callWith(t.Context(), c, "read", RequestOptions{ConnectionClosedRetries: 1, TimeoutRetries: 1, Timeout: 150 * time.Millisecond})
			original := readCall(t, first)
			first.CloseNow()
			second := await(t, sockets)
			defer second.CloseNow()
			a := readCall(t, second)
			b := readCall(t, second)
			ids := map[string]bool{}
			for _, frame := range []map[string]json.RawMessage{original, a, b} {
				ids[string(frame["id"])] = true
				if frame["data"] != nil {
					t.Fatal("omitted data became present")
				}
			}
			if len(ids) != 3 {
				t.Fatal("attempt reused a request ID")
			}
			r := await(t, result)
			expectTimeout(t, r.err, TimeoutResponse)
			check := call(t.Context(), c, "after")
			frame := readCall(t, second)
			if string(frame["action"]) != `"after"` {
				t.Fatal("exceeded timeout budget")
			}
			send(t, second, fmt.Sprintf(`{"id":%s}`, frame["id"]))
			if r := await(t, check); r.err != nil {
				t.Fatal(r.err)
			}
		})
	}
}

func TestRetryRefreshesQueryAndPreservesEndpoint(t *testing.T) {
	var n atomic.Int32
	queries := make(chan url.Values, 4)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		queries <- r.URL.Query()
		if r.URL.Query().Get("a b") == "x&1" {
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		defer ws.CloseNow()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		_, data, err := ws.Read(ctx)
		if err != nil {
			t.Error(err)
			return
		}
		var req request
		if err := json.Unmarshal(data, &req); err != nil {
			t.Error(err)
			return
		}
		if err := ws.Write(ctx, websocket.MessageText, []byte(fmt.Sprintf(`{"id":%q,"data":42}`, req.ID))); err != nil {
			t.Error(err)
		}
	}))
	defer ts.Close()
	c, err := New("ws"+strings.TrimPrefix(ts.URL, "http")+"?fixed=a%26b", &Options{DisableReconnect: true, Query: func(context.Context) (url.Values, error) {
		return url.Values{"a b": {fmt.Sprintf("x&%d", n.Add(1))}}, nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	value, err := RequestWithOptions[int](t.Context(), c, "read", RequestOptions{ConnectionClosedRetries: 1})
	if err != nil || value != 42 || n.Load() != 2 {
		t.Fatalf("retry %d: %v", value, err)
	}
	for _, expected := range []string{"x&1", "x&2"} {
		q := await(t, queries)
		if q.Get("fixed") != "a&b" || q.Get("a b") != expected || len(q["a b"]) != 1 {
			t.Fatal(q)
		}
	}
}

func TestRetryNeverCrossesDisconnect(t *testing.T) {
	c, first, sockets := open(t, Options{})
	result := callWith(t.Context(), c, "old", RequestOptions{ConnectionClosedRetries: 3, TimeoutRetries: 3, RetryJitter: time.Minute})
	readCall(t, first)
	first.CloseRead(t.Context())
	if err := c.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := await(t, sockets)
	defer second.CloseNow()
	if r := await(t, result); !errors.Is(r.err, ErrDisconnected) {
		t.Fatalf("unexpected old call: %v", r.err)
	}
	next := call(t.Context(), c, "new")
	frame := readCall(t, second)
	if string(frame["action"]) != `"new"` {
		t.Fatal("replayed across disconnect")
	}
	send(t, second, fmt.Sprintf(`{"id":%s}`, frame["id"]))
	if r := await(t, next); r.err != nil {
		t.Fatal(r.err)
	}
}

func TestNoRetryOnServerErrorCancellationOrOverride(t *testing.T) {
	c, ws, _ := open(t, Options{RequestOptions: func(string) RequestOptions { return RequestOptions{TimeoutRetries: 3, ConnectionClosedRetries: 3} }})
	failed := call(t.Context(), c, "denied")
	frame := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"error":"denied"}`, frame["id"]))
	var serverErr *ResponseError
	if r := await(t, failed); !errors.As(r.err, &serverErr) || serverErr.Code != "denied" {
		t.Fatal(r)
	}
	ctx, cancel := context.WithCancel(t.Context())
	waiting := callWith(ctx, c, "canceled", RequestOptions{Timeout: NoTimeout})
	readCall(t, ws)
	cancel()
	if r := await(t, waiting); !errors.Is(r.err, context.Canceled) {
		t.Fatal(r)
	}
	_, err := c.CallWithOptions(t.Context(), "single", RequestOptions{Timeout: 70 * time.Millisecond, DisableRetries: true})
	expectTimeout(t, err, TimeoutResponse)
	if string(readCall(t, ws)["action"]) != `"single"` {
		t.Fatal("unexpected repeat")
	}
	if err := c.SendText(t.Context(), "marker"); err != nil {
		t.Fatal(err)
	}
	if readText(t, ws) != "marker" {
		t.Fatal("replayed after disabling retries")
	}
}

type invalidPayload struct{ calls *atomic.Int32 }

func (v invalidPayload) MarshalJSON() ([]byte, error) { v.calls.Add(1); return nil, ErrDisconnected }

func TestInvalidPoliciesAndPayloadsDoNotDial(t *testing.T) {
	var attempts, marshals atomic.Int32
	c, err := New("ws://example.invalid/ws", &Options{Query: func(context.Context) (url.Values, error) {
		attempts.Add(1)
		return nil, errors.New("private marker")
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	for _, p := range []RequestOptions{{Timeout: -time.Second}, {TimeoutRetries: -1}, {ConnectionClosedRetries: -1}, {RetryJitter: -1}} {
		if _, err := c.CallWithOptions(t.Context(), "test", p); err == nil {
			t.Fatal("invalid policy")
		}
	}
	p := RequestOptions{ConnectionClosedRetries: 3}
	if _, err := c.CallWithOptions(t.Context(), "test", p, invalidPayload{&marshals}); !errors.Is(err, ErrDisconnected) {
		t.Fatal(err)
	}
	if attempts.Load() != 0 || marshals.Load() != 1 {
		t.Fatal("retried a serialization error")
	}
	if _, err := c.CallWithOptions(t.Context(), "test", p); !errors.Is(err, ErrConfiguration) || strings.Contains(err.Error(), "private") {
		t.Fatal("query failure exposed credentials")
	}
	if attempts.Load() != 1 || c.PendingRequestCount() != 0 {
		t.Fatal("query failure was retried")
	}
}

func TestNoRetryOnProtocolViolation(t *testing.T) {
	c, ws, _ := open(t, Options{})
	result := callWith(t.Context(), c, "read", RequestOptions{TimeoutRetries: 2, ConnectionClosedRetries: 2})
	readCall(t, ws)
	send(t, ws, "{")
	if r := await(t, result); !errors.Is(r.err, ErrProtocol) {
		t.Fatal(r.err)
	}
	await(t, c.Done())
}

func TestRetryAfterInitialConnectionDeadline(t *testing.T) {
	endpoint, sockets := peer(t)
	var attempts atomic.Int32
	c, err := New(endpoint, &Options{
		DisableReconnect: true, ConnectTimeout: 150 * time.Millisecond,
		Query: func(ctx context.Context) (url.Values, error) {
			if attempts.Add(1) == 1 {
				<-ctx.Done()
				// Let the first readiness wait expire before the dial returns.
				time.Sleep(15 * time.Millisecond)
				return nil, ctx.Err()
			}
			return nil, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	result := callWith(t.Context(), c, "read", RequestOptions{ConnectionClosedRetries: 1})
	select {
	case r := <-result:
		t.Fatalf("retry reused expired attempt: %v", r.err)
	case ws := <-sockets:
		defer ws.CloseNow()
		m := readCall(t, ws)
		send(t, ws, fmt.Sprintf(`{"id":%s,"data":42}`, m["id"]))
		if r := await(t, result); r.err != nil || string(r.data) != "42" {
			t.Fatal(r)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("missing connection retry")
	}
}
