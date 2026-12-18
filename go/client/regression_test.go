package client

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func TestDialHidesCredentials(t *testing.T) {
	const marker = "test-marker"
	transport := &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		return nil, errors.New("mock unavailable")
	}}
	_, err := Dial(t.Context(), "ws://example.invalid/ws?token="+marker, &Options{DisableReconnect: true, HTTPClient: &http.Client{Transport: transport}})
	if err == nil || strings.Contains(err.Error(), marker) {
		t.Fatal("dial failure exposed endpoint credentials or was ignored")
	}

	url, sockets := peer(t)
	_, err = Dial(t.Context(), url, &Options{Token: func(context.Context) (string, error) { return "", errors.New(marker) }})
	await(t, sockets).CloseNow()
	if !errors.Is(err, ErrAuthentication) || strings.Contains(err.Error(), marker) {
		t.Fatal("unsafe or unclassified token provider error")
	}
}

func TestReconnectStopsOnAccessDenied(t *testing.T) {
	for _, status := range []int{401, 403} {
		t.Run(fmt.Sprint(status), func(t *testing.T) {
			var attempts atomic.Int32
			first := make(chan *websocket.Conn, 1)
			unexpected := make(chan struct{}, 1)
			ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch attempts.Add(1) {
				case 1:
					ws, err := websocket.Accept(w, r, nil)
					if err != nil {
						t.Error(err)
						return
					}
					first <- ws
				case 2:
					http.Error(w, "denied", status)
				default:
					select {
					case unexpected <- struct{}{}:
					default:
					}
					http.Error(w, "unexpected reconnect", status)
				}
			}))
			defer ts.Close()
			c, err := Dial(t.Context(), "ws"+strings.TrimPrefix(ts.URL, "http"), &Options{ReconnectDelay: 10 * time.Millisecond})
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			await(t, first).CloseNow()
			select {
			case <-c.Done():
				if !errors.Is(c.Err(), ErrAuthentication) || !strings.Contains(c.Err().Error(), fmt.Sprint(status)) {
					t.Fatal(c.Err())
				}
			case <-unexpected:
				t.Fatal("retried a rejected upgrade")
			case <-time.After(3 * time.Second):
				t.Fatal("client still reconnecting")
			}
		})
	}
}

func TestOversizeIsTerminal(t *testing.T) {
	c, ws, sockets := open(t, Options{MaxMessageBytes: 64, ReconnectDelay: time.Millisecond})
	send(t, ws, strings.Repeat("x", 100))
	select {
	case <-c.Done():
		if !errors.Is(c.Err(), ErrProtocol) {
			t.Fatal(c.Err())
		}
	case extra := <-sockets:
		extra.CloseNow()
		t.Fatal("unexpected reconnect after read limit")
	case <-time.After(3 * time.Second):
		t.Fatal("client did not stop")
	}
}

func authenticatedPeer(t *testing.T, opts Options) (*Client, *websocket.Conn, <-chan *websocket.Conn) {
	t.Helper()
	url, sockets := peer(t)
	opts.Token = func(context.Context) (string, error) { return "fresh", nil }
	opts.ReconnectDelay = 5 * time.Millisecond
	type result struct {
		c   *Client
		err error
	}
	opened := make(chan result, 1)
	go func() { c, err := Dial(t.Context(), url, &opts); opened <- result{c, err} }()
	first := await(t, sockets)
	if readText(t, first) != "auth:fresh" {
		t.Fatal("missing login")
	}
	send(t, first, "auth:success")
	r := await(t, opened)
	if r.err != nil {
		t.Fatal(r.err)
	}
	t.Cleanup(func() { first.CloseNow(); r.c.Close() })
	return r.c, first, sockets
}

func TestLostLogoutAckKeepsProviderDisabled(t *testing.T) {
	c, first, sockets := authenticatedPeer(t, Options{})
	result := make(chan error, 1)
	go func() { result <- c.Logout(t.Context()) }()
	if readText(t, first) != "logout" {
		t.Fatal("expected logout")
	}
	first.CloseNow()
	if err := await(t, result); err == nil {
		t.Fatal("lost acknowledgement accepted")
	}
	second := await(t, sockets)
	defer second.CloseNow()
	pending := call(t.Context(), c, "anonymous")
	msg := readCall(t, second)
	send(t, second, fmt.Sprintf(`{"id":%s}`, msg["id"]))
	if r := await(t, pending); r.err != nil {
		t.Fatal(r.err)
	}

	go func() { result <- c.Authenticate(t.Context(), "manual") }()
	if readText(t, second) != "auth:manual" {
		t.Fatal("missing manual login")
	}
	send(t, second, "auth:success")
	if err := await(t, result); err != nil {
		t.Fatal(err)
	}
	second.CloseNow()
	third := await(t, sockets)
	defer third.CloseNow()
	if readText(t, third) != "auth:fresh" {
		t.Fatal("manual login did not restore provider")
	}
	send(t, third, "auth:success")
}

func TestBusyLogoutPreservesAutomaticLogin(t *testing.T) {
	c, first, sockets := authenticatedPeer(t, Options{MaxPending: 1, ControlTimeout: 300 * time.Millisecond})
	pending := call(t.Context(), c, "blocked")
	readCall(t, first)
	if err := c.Logout(t.Context()); !errors.Is(err, ErrBusy) {
		t.Fatalf("expected busy, got %v", err)
	}
	first.CloseNow()
	await(t, pending)
	next := await(t, sockets)
	defer next.CloseNow()
	if readText(t, next) != "auth:fresh" {
		t.Fatal("rejected logout suppressed credentials")
	}
	send(t, next, "auth:success")
}

// Stall the first application write after the handshake. The transport remains
// healthy until the test releases it, independently of the caller's context.
type heldConn struct {
	net.Conn
	block            atomic.Bool
	started, release chan struct{}
	once             sync.Once
}

func (c *heldConn) Write(data []byte) (int, error) {
	if c.block.Load() {
		c.once.Do(func() { close(c.started) })
		<-c.release
	}
	return c.Conn.Write(data)
}

func TestCancelDuringWriteDoesNotBreakOtherCalls(t *testing.T) {
	conn := &heldConn{started: make(chan struct{}), release: make(chan struct{})}
	release := sync.OnceFunc(func() { close(conn.release) })
	defer release()
	transport := &http.Transport{DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
		var d net.Dialer
		raw, err := d.DialContext(ctx, network, addr)
		if err != nil {
			return nil, err
		}
		conn.Conn = raw
		return conn, nil
	}}
	c, ws, _ := open(t, Options{HTTPClient: &http.Client{Transport: transport}, DisableReconnect: true})
	first := call(t.Context(), c, "first")
	a := readCall(t, ws)
	conn.block.Store(true)
	ctx, cancel := context.WithCancel(t.Context())
	second := call(ctx, c, "second")
	await(t, conn.started)
	cancel()
	select {
	case r := <-second:
		if !errors.Is(r.err, context.Canceled) {
			t.Fatal(r.err)
		}
	case <-time.After(time.Second):
		t.Fatal("canceled caller still waiting on write")
	}
	queued, stop := context.WithTimeout(t.Context(), 100*time.Millisecond)
	defer stop()
	if err := c.Logout(queued); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("queued command: %v", err)
	}
	release()
	b := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":2}`, b["id"]))
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":1}`, a["id"]))
	if r := await(t, first); r.err != nil || string(r.data) != "1" {
		t.Fatal(r)
	}
	third := call(t.Context(), c, "third")
	m := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s}`, m["id"]))
	if r := await(t, third); r.err != nil {
		t.Fatal(r.err)
	}
}

func TestUnexpectedAcknowledgementsDoNotConsumeCommands(t *testing.T) {
	c, ws, _ := open(t, Options{DisableReconnect: true})
	for _, msg := range []string{"auth:success", `{"id":"@auth"}`, `{"id":"","error":"darkws:error:invalid-request"}`} {
		send(t, ws, msg)
	}
	done := make(chan error, 1)
	go func() { done <- c.Authenticate(t.Context(), "valid") }()
	if readText(t, ws) != "auth:valid" {
		t.Fatal("missing login")
	}
	send(t, ws, "logout:success")
	send(t, ws, "auth:success")
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
	pending := call(t.Context(), c, "test")
	m := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"error":"","data":7}`, m["id"]))
	var e *ResponseError
	if r := await(t, pending); !errors.As(r.err, &e) || e.Code != "" || string(e.Data) != "7" {
		t.Fatal(r)
	}
}

func TestTypedNullResult(t *testing.T) {
	c, ws, _ := open(t, Options{})
	done := make(chan error, 1)
	go func() { _, err := Request[int](t.Context(), c, "test"); done <- err }()
	m := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":null}`, m["id"]))
	var mismatch *json.UnmarshalTypeError
	if err := await(t, done); !errors.As(err, &mismatch) {
		t.Fatalf("expected type error, got %v", err)
	}
	go func() {
		n, err := Request[*int](t.Context(), c, "nullable")
		if n != nil {
			err = errors.New("expected a nil pointer")
		}
		done <- err
	}()
	m = readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":null}`, m["id"]))
	if err := await(t, done); err != nil {
		t.Fatal(err)
	}
}

func TestReplyDeadlineStartsAfterReconnect(t *testing.T) {
	c, first, sockets := open(t, Options{RequestTimeout: 150 * time.Millisecond, ReconnectDelay: 300 * time.Millisecond})
	lost := call(t.Context(), c, "disconnect")
	readCall(t, first)
	first.CloseNow()
	if r := await(t, lost); !errors.Is(r.err, ErrDisconnected) {
		t.Fatal(r.err)
	}
	next := call(t.Context(), c, "queued")
	ws := await(t, sockets)
	defer ws.CloseNow()
	msg := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s,"data":42}`, msg["id"]))
	if r := await(t, next); r.err != nil || string(r.data) != "42" {
		t.Fatal(r)
	}
	if _, err := c.Call(t.Context(), "unanswered"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestLoginAckCannotUndoQueuedLogout(t *testing.T) {
	c, ws, sockets := authenticatedPeer(t, Options{})
	login := make(chan error, 1)
	go func() { login <- c.Authenticate(t.Context(), "manual") }()
	if readText(t, ws) != "auth:manual" {
		t.Fatal("expected login")
	}
	logout := make(chan error, 1)
	go func() { logout <- c.Logout(t.Context()) }()
	deadline := time.After(3 * time.Second)
	for {
		c.mu.Lock()
		suppressed := c.loggedOut
		c.mu.Unlock()
		if suppressed {
			break
		}
		select {
		case <-deadline:
			t.Fatal("logout did not suppress provider")
		case <-time.After(time.Millisecond):
		}
	}
	send(t, ws, "auth:success")
	if err := await(t, login); err != nil {
		t.Fatal(err)
	}
	if readText(t, ws) != "logout" {
		t.Fatal("expected logout")
	}
	ws.CloseNow()
	if err := await(t, logout); err == nil {
		t.Fatal("unexpected success")
	}
	next := await(t, sockets)
	defer next.CloseNow()
	request := call(t.Context(), c, "anonymous")
	m := readCall(t, next)
	send(t, next, fmt.Sprintf(`{"id":%s}`, m["id"]))
	if r := await(t, request); r.err != nil {
		t.Fatal(r.err)
	}
}
