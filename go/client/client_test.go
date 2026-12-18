package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func await[T any](t *testing.T, ch <-chan T) T {
	t.Helper()
	select {
	case v := <-ch:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for event")
		panic("unreachable")
	}
}

// Use the same language-neutral response fixtures as the .NET server tests.
func TestSharedProtocolReplies(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/test-vectors/websocket.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("fixtures only ship in the full repository")
	}
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version   string
		Exchanges []struct{ Receive []json.RawMessage }
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || fixture.Version != "1.0" {
		t.Fatalf("fixture %s: %v", fixture.Version, err)
	}
	c, ws, _ := open(t, Options{})
	sub, err := c.Subscribe("hello")
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, ex := range fixture.Exchanges {
		for _, data := range ex.Receive {
			if data[0] != '{' {
				continue
			}
			var msg struct {
				ID, Error string
				Data      json.RawMessage
			}
			if err := json.Unmarshal(data, &msg); err != nil {
				t.Fatal(err)
			}
			if msg.ID == "" {
				continue
			} // A conforming client never sends a reserved ID.
			if msg.ID == "@" {
				send(t, ws, string(data))
				if await(t, sub.C) != nil || sub.Err() != nil {
					t.Fatal("expected a broadcast without data")
				}
				continue
			}
			result := call(t.Context(), c, "fixture")
			request := readCall(t, ws)
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(data, &fields); err != nil {
				t.Fatal(err)
			}
			fields["id"] = request["id"]
			wire, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			send(t, ws, string(wire))
			got := await(t, result)
			if msg.Error != "" {
				var response *ResponseError
				if !errors.As(got.err, &response) || response.Error() != msg.Error || string(response.Data) != string(msg.Data) {
					t.Fatal(got)
				}
			} else if got.err != nil || string(got.data) != string(msg.Data) {
				t.Fatal(got)
			}
			count++
		}
	}
	if count == 0 {
		t.Fatal("missing response fixtures")
	}
}

func peer(t *testing.T) (string, <-chan *websocket.Conn) {
	connections := make(chan *websocket.Conn, 8)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Errorf("accept: %v", err)
			return
		}
		select {
		case connections <- ws:
		case <-t.Context().Done():
			ws.CloseNow()
		}
	}))
	t.Cleanup(server.Close)
	return "ws" + strings.TrimPrefix(server.URL, "http"), connections
}

func open(t *testing.T, opts Options) (*Client, *websocket.Conn, <-chan *websocket.Conn) {
	t.Helper()
	url, connections := peer(t)
	c, err := Dial(t.Context(), url, &opts)
	if err != nil {
		t.Fatal(err)
	}
	ws := await(t, connections)
	t.Cleanup(func() { ws.CloseNow(); c.Close() })
	return c, ws, connections
}

func readText(t *testing.T, ws *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	typ, data, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("read text: %v %v", typ, err)
	}
	return string(data)
}

func send(t *testing.T, ws *websocket.Conn, text string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(text)); err != nil {
		t.Fatal(err)
	}
}

func readCall(t *testing.T, ws *websocket.Conn) map[string]json.RawMessage {
	t.Helper()
	var m map[string]json.RawMessage
	if err := json.Unmarshal([]byte(readText(t, ws)), &m); err != nil {
		t.Fatal(err)
	}
	id, ok := textField(m["id"])
	if !ok || id == "@" || id == "@auth" {
		t.Fatalf("bad id: %q", id)
	}
	return m
}

func call(ctx context.Context, c *Client, action string, payload ...any) <-chan reply {
	out := make(chan reply, 1)
	go func() { v, err := c.Call(ctx, action, payload...); out <- reply{v, err} }()
	return out
}

func TestOutOfOrderAndMissingData(t *testing.T) {
	c, ws, _ := open(t, Options{})
	a := call(t.Context(), c, "first")
	one := readCall(t, ws)
	b := call(t.Context(), c, "second", nil)
	two := readCall(t, ws)
	if one["data"] != nil || string(two["data"]) != "null" || string(one["id"]) == string(two["id"]) {
		t.Fatal("request envelope mismatch")
	}
	send(t, ws, fmt.Sprintf(`{"id":%s,"error":"bad","data":false}`, two["id"]))
	send(t, ws, fmt.Sprintf(`{"id":%s}`, one["id"]))
	if r := await(t, a); r.err != nil || r.data != nil {
		t.Fatal(r)
	}
	var e *ResponseError
	if r := await(t, b); !errors.As(r.err, &e) || e.Code != "bad" || string(e.Data) != "false" {
		t.Fatal(r)
	}
	if c.PendingRequestCount() != 0 {
		t.Fatal("pending entries left behind")
	}
}

func TestTypedResults(t *testing.T) {
	c, ws, _ := open(t, Options{})
	for _, tc := range []struct {
		fields  string
		want    int
		wantErr error
	}{
		{`,"data":23`, 23, nil}, {"", 0, ErrNoData}, {`,"error":"rejected"`, 0, &ResponseError{}},
		{`,"data":"wrong"`, 0, &json.UnmarshalTypeError{}},
	} {
		result := make(chan error, 1)
		go func() {
			value, err := Request[int](t.Context(), c, "read")
			if value != tc.want {
				err = fmt.Errorf("wrong value %d", value)
			}
			result <- err
		}()
		m := readCall(t, ws)
		send(t, ws, fmt.Sprintf(`{"id":%s%s}`, m["id"], tc.fields))
		err := await(t, result)
		var serverErr *ResponseError
		var typeErr *json.UnmarshalTypeError
		switch tc.wantErr.(type) {
		case *ResponseError:
			if !errors.As(err, &serverErr) || serverErr.Code != "rejected" {
				t.Fatal(err)
			}
		case *json.UnmarshalTypeError:
			if !errors.As(err, &typeErr) {
				t.Fatal(err)
			}
		default:
			if !errors.Is(err, tc.wantErr) {
				t.Fatal(err)
			}
		}
	}
}

func TestValidationAndClose(t *testing.T) {
	ctx := t.Context()
	if _, err := Dial(ctx, "https://localhost", nil); err == nil {
		t.Fatal("invalid URL accepted")
	}
	for _, opts := range []Options{{MaxPending: -1}, {PongTimeout: -2}, {MaxMessageBytes: -2}} {
		if _, err := Dial(ctx, "ws://localhost", &opts); err == nil {
			t.Fatal("invalid options accepted")
		}
	}
	c, ws, _ := open(t, Options{})
	if _, err := c.Subscribe(" "); err == nil {
		t.Fatal("blank subscription")
	}
	if _, err := c.Call(ctx, " "); err == nil {
		t.Fatal("blank action")
	}
	if _, err := c.Call(ctx, "a", 1, 2); err == nil {
		t.Fatal("multiple payloads")
	}
	if _, err := c.Call(ctx, "a", make(chan int)); err == nil {
		t.Fatal("invalid payload")
	}
	if err := c.Authenticate(ctx, ""); !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
	sub, _ := c.Subscribe("updates")
	pending := call(ctx, c, "read")
	readCall(t, ws)
	ws.CloseRead(ctx)
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if r := await(t, pending); !errors.Is(r.err, ErrClosed) {
		t.Fatal(r.err)
	}
	if !errors.Is(sub.Err(), ErrClosed) {
		t.Fatal(sub.Err())
	}
	if _, err := c.Subscribe("updates"); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
	if err := c.Logout(ctx); !errors.Is(err, ErrClosed) {
		t.Fatal(err)
	}
}

func TestRejectedTokenFailsDial(t *testing.T) {
	url, connections := peer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := Dial(ctx, url, &Options{Token: func(context.Context) (string, error) { return "expired", nil }})
		result <- err
	}()
	ws := await(t, connections)
	defer ws.CloseNow()
	if readText(t, ws) != "auth:expired" {
		t.Fatal("missing auth command")
	}
	send(t, ws, "auth:failed")
	if err := await(t, result); !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
}

func TestCanceledRequestIgnoresLateReplyAndReleasesCapacity(t *testing.T) {
	c, ws, _ := open(t, Options{MaxPending: 1})
	ctx, cancel := context.WithCancel(t.Context())
	a := call(ctx, c, "first")
	one := readCall(t, ws)
	if _, err := c.Call(t.Context(), "full"); !errors.Is(err, ErrBusy) {
		t.Fatal(err)
	}
	cancel()
	if r := await(t, a); !errors.Is(r.err, context.Canceled) {
		t.Fatal(r)
	}
	b := call(t.Context(), c, "second")
	two := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":0}`, one["id"]))
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":1}`, two["id"]))
	if r := await(t, b); r.err != nil || string(r.data) != "1" {
		t.Fatal(r)
	}
}

func TestSubscriptionOverflowIsIsolated(t *testing.T) {
	c, ws, _ := open(t, Options{SubscriptionBuffer: 1})
	slow, _ := c.Subscribe("updated")
	other, _ := c.Subscribe("ready")
	send(t, ws, `{"id":"@","action":"updated","data":null}`)
	send(t, ws, `{"id":"@","action":"updated","data":42}`)
	send(t, ws, `{"id":"@","action":"ready"}`)
	if await(t, other.C) != nil || other.Err() != nil {
		t.Fatal("other subscription lost")
	}
	if string(await(t, slow.C)) != "null" || !errors.Is(slow.Err(), ErrSlowConsumer) {
		t.Fatal(slow.Err())
	}
	other.Close()
	other.Close()
	if _, ok := <-other.C; ok {
		t.Fatal("subscription still open")
	}
}

func TestHeartbeatRequiresTextPong(t *testing.T) {
	c, ws, _ := open(t, Options{PingInterval: 10 * time.Millisecond, PongTimeout: 250 * time.Millisecond, DisableReconnect: true})
	if readText(t, ws) != "ping" {
		t.Fatal("expected ping")
	}
	send(t, ws, "pong")
	if readText(t, ws) != "ping" {
		t.Fatal("expected next ping")
	}
	await(t, c.Done())
	if !errors.Is(c.Err(), ErrDisconnected) {
		t.Fatal(c.Err())
	}
}

func TestControlTimeoutDiscardsSocket(t *testing.T) {
	c, ws, _ := open(t, Options{DisableReconnect: true, ControlTimeout: 250 * time.Millisecond})
	result := make(chan error, 1)
	go func() { result <- c.Authenticate(t.Context(), "first") }()
	if readText(t, ws) != "auth:first" {
		t.Fatal("bad authentication request")
	}
	if err := await(t, result); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	await(t, c.Done())
	if _, err := c.Call(t.Context(), "late"); err == nil {
		t.Fatal("socket still active")
	}
}

func TestReconnectRestoresBeforeCallsAndHonorsLogout(t *testing.T) {
	url, connections := peer(t)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	type dialResult struct {
		c   *Client
		err error
	}
	result := make(chan dialResult, 1)
	go func() {
		c, err := Dial(ctx, url, &Options{
			ReconnectDelay: time.Millisecond,
			Token:          func(context.Context) (string, error) { return "fresh", nil },
		})
		result <- dialResult{c, err}
	}()
	first := await(t, connections)
	if readText(t, first) != "auth:fresh" {
		t.Fatal("expected login")
	}
	send(t, first, "auth:success")
	d := await(t, result)
	if d.err != nil {
		t.Fatal(d.err)
	}
	c := d.c
	defer c.Close()
	pending := call(ctx, c, "unsafe")
	readCall(t, first)
	first.CloseNow()
	if r := await(t, pending); !errors.Is(r.err, ErrDisconnected) {
		t.Fatal(r)
	}
	queued := call(ctx, c, "queued")
	second := await(t, connections)
	defer second.CloseNow()
	if readText(t, second) != "auth:fresh" {
		t.Fatal("sent before authentication")
	}
	send(t, second, "auth:success")
	m := readCall(t, second)
	if string(m["action"]) != `"queued"` {
		t.Fatal("replayed a pending request")
	}
	send(t, second, fmt.Sprintf(`{"id":%s}`, m["id"]))
	if r := await(t, queued); r.err != nil {
		t.Fatal(r.err)
	}
	logout := make(chan error, 1)
	go func() { logout <- c.Logout(ctx) }()
	if readText(t, second) != "logout" {
		t.Fatal("expected logout")
	}
	send(t, second, "logout:success")
	if err := await(t, logout); err != nil {
		t.Fatal(err)
	}
	second.CloseNow()
	third := await(t, connections)
	defer third.CloseNow()
	after := call(ctx, c, "anonymous")
	msg := readCall(t, third)
	send(t, third, fmt.Sprintf(`{"id":%s}`, msg["id"]))
	if r := await(t, after); r.err != nil {
		t.Fatal(r.err)
	}
}

func TestInvalidMessagesAndReadLimit(t *testing.T) {
	for _, tc := range []struct {
		name, message string
		typ           websocket.MessageType
		want          error
	}{
		{"binary", "{}", websocket.MessageBinary, ErrProtocol},
		{"malformed", "{", websocket.MessageText, ErrProtocol},
		{"invalid id", `{"id":1}`, websocket.MessageText, ErrProtocol},
		{"missing action", `{"id":"@"}`, websocket.MessageText, ErrProtocol},
		{"bad error", `{"id":"1","error":null}`, websocket.MessageText, ErrProtocol},
		{"oversize", strings.Repeat("x", 100), websocket.MessageText, ErrProtocol},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, ws, _ := open(t, Options{DisableReconnect: true, MaxMessageBytes: 64})
			if err := ws.Write(t.Context(), tc.typ, []byte(tc.message)); err != nil {
				t.Fatal(err)
			}
			await(t, c.Done())
			if !errors.Is(c.Err(), tc.want) {
				t.Fatal(c.Err())
			}
		})
	}
}
