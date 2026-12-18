package client

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

func expectState(t *testing.T, events <-chan StateChange, previous, next State) StateChange {
	t.Helper()
	change := await(t, events)
	if change.Previous != previous || change.State != next {
		t.Fatalf("expected %s -> %s, got %+v", previous, next, change)
	}
	return change
}

func expectTimeout(t *testing.T, err error, want TimeoutStage) {
	t.Helper()
	var timeout *TimeoutError
	if !errors.As(err, &timeout) || timeout.Stage != want || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected %s timeout, got %T %v", want, err, err)
	}
}

func TestLazyConnectAndReusableDisconnect(t *testing.T) {
	url, sockets := peer(t)
	events := make(chan StateChange, 10)
	c, err := New(url, &Options{OnStateChanged: func(change StateChange) { events <- change }})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if c.State() != Disconnected || c.Err() != nil {
		t.Fatal(c.State())
	}
	sub, err := c.Subscribe("updated")
	if err != nil {
		t.Fatal(err)
	}
	firstCycle := c.Done()
	pending := call(t.Context(), c, "start")
	first := await(t, sockets)
	defer first.CloseNow()
	readCall(t, first)
	expectState(t, events, Disconnected, Connecting)
	expectState(t, events, Connecting, Connected)
	if err := c.Reconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(sockets) != 0 {
		t.Fatal("replaced a healthy socket")
	}
	first.CloseRead(t.Context())
	if err := c.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	await(t, firstCycle)
	expectState(t, events, Connected, Disconnected)
	if r := await(t, pending); !errors.Is(r.err, ErrDisconnected) {
		t.Fatal(r.err)
	}
	if _, err := c.Call(t.Context(), "stopped"); !errors.Is(err, ErrDisconnected) {
		t.Fatal(err)
	}
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	second := await(t, sockets)
	defer second.CloseNow()
	expectState(t, events, Disconnected, Connecting)
	expectState(t, events, Connecting, Connected)
	if c.Done() == firstCycle || c.Err() != nil {
		t.Fatal("cycle not renewed")
	}
	send(t, second, `{"id":"@","action":"updated","data":9}`)
	if string(await(t, sub.C)) != "9" {
		t.Fatal("lost subscription")
	}
	second.CloseRead(t.Context())
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	expectState(t, events, Connected, Closed)
	if c.State() != Closed || !errors.Is(sub.Err(), ErrClosed) || !errors.Is(c.Connect(t.Context()), ErrClosed) {
		t.Fatal("close must be final")
	}
}

func TestReconnectSkipsBackoffAndReportsPeerClose(t *testing.T) {
	states := make(chan StateChange, 10)
	failures := make(chan error, 4)
	c, first, sockets := open(t, Options{
		ReconnectDelay: time.Minute,
		OnStateChanged: func(e StateChange) { states <- e },
		OnError:        func(err error) { failures <- err },
	})
	expectState(t, states, Disconnected, Connecting)
	expectState(t, states, Connecting, Connected)
	cycleDone := c.Done()
	old := call(t.Context(), c, "old")
	readCall(t, first)
	first.Close(websocket.StatusGoingAway, "private-marker")
	if r := await(t, old); !errors.Is(r.err, ErrDisconnected) {
		t.Fatal(r.err)
	}
	change := expectState(t, states, Connected, Reconnecting)
	var transport *ConnectionError
	if !errors.As(change.Reason, &transport) || transport.CloseStatus != 1001 || transport.CloseReason != "private-marker" || strings.Contains(transport.Error(), "private-marker") {
		t.Fatal("invalid close details")
	}
	if !errors.Is(await(t, failures), ErrDisconnected) {
		t.Fatal("missing background error")
	}
	next := call(t.Context(), c, "new")
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := c.Reconnect(ctx); err != nil {
		t.Fatal(err)
	}
	second := await(t, sockets)
	defer second.CloseNow()
	expectState(t, states, Reconnecting, Connected)
	if cycleDone != c.Done() || c.State() != Connected {
		t.Fatal("recovery ended cycle")
	}
	request := readCall(t, second)
	if string(request["action"]) != `"new"` {
		t.Fatal("old request replayed")
	}
	send(t, second, fmt.Sprintf(`{"id":%s,"error":"denied"}`, request["id"]))
	var e *ResponseError
	if r := await(t, next); !errors.As(r.err, &e) || e.Action != "new" || fmt.Sprintf("%q", e.RequestID) != string(request["id"]) {
		t.Fatal("missing request metadata")
	}
}

func TestReconnectInterruptsAuthenticationAndPreservesWaiters(t *testing.T) {
	url, sockets := peer(t)
	var n atomic.Int32
	acquiring := make(chan struct{})
	c, err := New(url, &Options{Token: func(ctx context.Context) (string, error) {
		if n.Add(1) == 1 {
			close(acquiring)
			<-ctx.Done()
			return "", ctx.Err()
		}
		return "valid", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	queued := call(t.Context(), c, "queued")
	first := await(t, sockets)
	defer first.CloseNow()
	await(t, acquiring)
	caller, cancel := context.WithTimeout(t.Context(), 40*time.Millisecond)
	defer cancel()
	if err := c.Connect(caller); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
	if c.State() != Connecting || n.Load() != 1 {
		t.Fatal("waiter canceled shared connection")
	}
	ready := make(chan error, 1)
	go func() { ready <- c.Reconnect(t.Context()) }()
	second := await(t, sockets)
	defer second.CloseNow()
	if readText(t, second) != "auth:valid" || c.State() != Connecting {
		t.Fatal("marked ready before authentication")
	}
	send(t, second, "auth:success")
	if err := await(t, ready); err != nil {
		t.Fatal(err)
	}
	request := readCall(t, second)
	send(t, second, fmt.Sprintf(`{"id":%s,"data":1}`, request["id"]))
	if r := await(t, queued); r.err != nil || string(r.data) != "1" {
		t.Fatal(r)
	}
}

func TestExplicitConnectAfterRejectedUpgrade(t *testing.T) {
	var n atomic.Int32
	peers := make(chan *websocket.Conn, 1)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			http.Error(w, "denied", 403)
			return
		}
		ws, err := websocket.Accept(w, r, nil)
		if err != nil {
			t.Error(err)
			return
		}
		peers <- ws
	}))
	defer ts.Close()
	c, err := New("ws"+strings.TrimPrefix(ts.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	var e *ConnectionError
	if err := c.Connect(t.Context()); !errors.As(err, &e) || e.HTTPStatus != 403 || !errors.Is(err, ErrAuthentication) {
		t.Fatal(err)
	}
	if c.State() != Disconnected {
		t.Fatal(c.State())
	}
	if err := c.Reconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	ws := await(t, peers)
	defer ws.CloseNow()
	if c.State() != Connected || c.Err() != nil {
		t.Fatal("failed to recover")
	}
}

func TestSlowObserverAndPanicDoNotBlockReader(t *testing.T) {
	blocked := make(chan struct{})
	release := make(chan struct{})
	faults := make(chan error, 1)
	c, ws, _ := open(t, Options{
		SubscriptionBuffer: 1,
		OnStateChanged: func(e StateChange) {
			if e.State == Connecting {
				close(blocked)
				<-release
				panic("observer")
			}
		},
		OnError: func(err error) { faults <- err },
	})
	await(t, blocked)
	defer func() {
		select {
		case <-release:
		default:
			close(release)
		}
	}()
	sub, _ := c.Subscribe("change")
	for range 2 {
		send(t, ws, `{"id":"@","action":"change","data":1}`)
	}
	pending := call(t.Context(), c, "ready")
	m := readCall(t, ws)
	send(t, ws, fmt.Sprintf(`{"id":%s}`, m["id"]))
	if r := await(t, pending); r.err != nil || !errors.Is(sub.Err(), ErrSlowConsumer) {
		t.Fatal("blocked reader")
	}
	close(release)
	if !errors.Is(await(t, faults), ErrSlowConsumer) {
		t.Fatal("missing overflow event")
	}
}

func TestDisconnectCancelsOpeningAndRejectsOldWaiters(t *testing.T) {
	type key struct{}
	url, sockets := peer(t)
	started, stopped := make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	c, err := New(url, &Options{Token: func(ctx context.Context) (string, error) {
		if calls.Add(1) == 1 {
			if ctx.Value(key{}) != "first" {
				t.Error("initial context lost")
			}
			close(started)
			<-ctx.Done()
			close(stopped)
			return "", ctx.Err()
		}
		return "valid", nil
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	first := call(context.WithValue(t.Context(), key{}, "first"), c, "before")
	await(t, started)
	defer await(t, sockets).CloseNow()
	if err := c.Disconnect(t.Context()); err != nil {
		t.Fatal(err)
	}
	await(t, stopped)
	start := make(chan error, 1)
	go func() { start <- c.Connect(t.Context()) }()
	second := await(t, sockets)
	defer second.CloseNow()
	if readText(t, second) != "auth:valid" {
		t.Fatal("missing auth")
	}
	send(t, second, "auth:success")
	if err := await(t, start); err != nil {
		t.Fatal(err)
	}
	if r := await(t, first); !errors.Is(r.err, ErrDisconnected) {
		t.Fatalf("old call escaped into next cycle: %+v", r)
	}
}

func TestStateObserverMayCallClose(t *testing.T) {
	url, sockets := peer(t)
	closed := make(chan error, 1)
	trigger := make(chan struct{})
	var c *Client
	var err error
	c, err = New(url, &Options{OnStateChanged: func(e StateChange) {
		if e.State == Connected {
			<-trigger
			closed <- c.Close()
		}
	}})
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	if err := c.Connect(t.Context()); err != nil {
		t.Fatal(err)
	}
	ws := await(t, sockets)
	defer ws.CloseNow()
	ws.CloseRead(t.Context())
	close(trigger)
	if err := await(t, closed); err != nil || c.State() != Closed {
		t.Fatalf("observer close: %v", err)
	}
}

func TestTimeoutStages(t *testing.T) {
	c, ws, _ := open(t, Options{RequestTimeout: 70 * time.Millisecond, SendTimeout: 60 * time.Millisecond, ControlTimeout: 100 * time.Millisecond, DisableReconnect: true})
	c.mu.Lock()
	s := c.cycle.active
	c.mu.Unlock()
	s.writer <- struct{}{}
	_, err := c.Call(t.Context(), "queued")
	<-s.writer
	expectTimeout(t, err, TimeoutSend)
	_, err = c.Call(t.Context(), "unanswered")
	expectTimeout(t, err, TimeoutResponse)
	readCall(t, ws)
	expectTimeout(t, c.Authenticate(t.Context(), "valid"), TimeoutControl)
	await(t, c.Done())
}

func TestConnectAndCloseTimeouts(t *testing.T) {
	url, sockets := peer(t)
	_, err := Dial(t.Context(), url, &Options{ConnectTimeout: 150 * time.Millisecond, Token: func(ctx context.Context) (string, error) { <-ctx.Done(); return "", ctx.Err() }})
	expectTimeout(t, err, TimeoutConnection)
	await(t, sockets).CloseNow()
	c, ws, _ := open(t, Options{CloseTimeout: 60 * time.Millisecond})
	expectTimeout(t, c.Close(), TimeoutClose)
	ws.CloseNow()
}

func TestHeartbeatResetsIdleIntervalAndRechecksWriter(t *testing.T) {
	const interval = 250 * time.Millisecond
	for _, mode := range []string{"incoming", "outgoing", "waiting-for-writer"} {
		t.Run(mode, func(t *testing.T) {
			c, ws, _ := open(t, Options{PingInterval: interval, PongTimeout: 150 * time.Millisecond, DisableReconnect: true})
			c.mu.Lock()
			s := c.cycle.active
			c.mu.Unlock()
			sub, _ := c.Subscribe("tick")
			if mode == "waiting-for-writer" {
				s.writer <- struct{}{}
				time.Sleep(interval + 60*time.Millisecond)
			} else {
				time.Sleep(interval * 2 / 3)
			}
			if mode == "outgoing" {
				call(t.Context(), c, "outgoing")
				readCall(t, ws)
			} else {
				send(t, ws, `{"id":"@","action":"tick","data":true}`)
				await(t, sub.C)
			}
			start := time.Now()
			if mode == "waiting-for-writer" {
				<-s.writer
			}
			if readText(t, ws) != "ping" || time.Since(start) < interval*2/3 {
				t.Fatal("heartbeat ignored recent activity")
			}
			send(t, ws, `{"id":"@","action":"tick","data":true}`)
			await(t, c.Done())
			expectTimeout(t, c.Err(), TimeoutPong)
			if !errors.Is(c.Err(), ErrDisconnected) {
				t.Fatal(c.Err())
			}
		})
	}
}
