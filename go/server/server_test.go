package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/interop"
	"github.com/Bobsans/DarkWS/go/v5/server"
	"github.com/coder/websocket"
)

func serve(t *testing.T, s *server.Server) string {
	ts := httptest.NewServer(s)
	t.Cleanup(ts.Close)
	t.Cleanup(func() { s.Close() })
	return "ws" + strings.TrimPrefix(ts.URL, "http")
}

func dial(t *testing.T, url string) *websocket.Conn {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	ws, _, err := websocket.Dial(ctx, url, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ws.CloseNow() })
	return ws
}

func send(t *testing.T, ws *websocket.Conn, message string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := ws.Write(ctx, websocket.MessageText, []byte(message)); err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, ws *websocket.Conn) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	typ, data, err := ws.Read(ctx)
	if err != nil || typ != websocket.MessageText {
		t.Fatalf("receive text: %v, %v", typ, err)
	}
	return string(data)
}

func expect(t *testing.T, ws *websocket.Conn, want string) {
	t.Helper()
	got := receive(t, ws)
	if got == want {
		return
	}
	var a, b any
	if json.Unmarshal([]byte(got), &a) != nil || json.Unmarshal([]byte(want), &b) != nil || !reflect.DeepEqual(a, b) {
		t.Fatalf("got %s, want %s", got, want)
	}
}

func TestWebSocketTranscript(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/test-vectors/websocket.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("fixtures only ship in the full repository")
	}
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version   string
		Exchanges []struct {
			Send    json.RawMessage
			Receive []json.RawMessage
		}
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || fixture.Version != "1.0" || len(fixture.Exchanges) == 0 {
		t.Fatalf("invalid fixture: %v", err)
	}
	text := func(raw json.RawMessage) string {
		var command string
		if json.Unmarshal(raw, &command) == nil {
			return command
		}
		return string(raw)
	}
	ws := dial(t, serve(t, interop.New()))
	for _, ex := range fixture.Exchanges {
		send(t, ws, text(ex.Send))
		for _, msg := range ex.Receive {
			expect(t, ws, text(msg))
		}
	}
}

func TestUpgradeAndShutdown(t *testing.T) {
	s := server.New(&server.Options{
		AllowedOrigins:               []string{"https://app.example"},
		AuthenticationQueryParameter: "credential", Authenticate: authenticate,
		KeepSessionOnFailedAuthentication: true,
	})
	server.Handle(s, "who", func(ctx context.Context, _ server.NoData) (string, error) {
		return server.SessionFromContext(ctx).ID, nil
	})
	endpoint := serve(t, s)
	plain := httptest.NewRecorder()
	s.ServeHTTP(plain, httptest.NewRequest(http.MethodGet, "/ws", nil))
	if plain.Code != http.StatusBadRequest {
		t.Fatal(plain.Code)
	}
	check := func(origin, token string, want int) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		defer cancel()
		ws, response, err := websocket.Dial(ctx, endpoint+"?credential="+token, &websocket.DialOptions{HTTPHeader: http.Header{"Origin": {origin}}})
		if ws != nil {
			ws.CloseNow()
		}
		if err == nil || response == nil || response.StatusCode != want {
			t.Fatalf("expected %d, got %v, %v", want, response, err)
		}
	}
	check("https://other.example", "a", 403)
	for _, token := range []string{"invalid", "error", "panic"} {
		check("https://app.example", token, 401)
	}
	ws := dial(t, endpoint+"?credential=first")
	send(t, ws, "auth:bad")
	expect(t, ws, "auth:failed")
	send(t, ws, `{"id":"1","action":"who"}`)
	expect(t, ws, `{"id":"1","data":"first"}`)
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	check("https://app.example", "a", 503)
}

func TestInvalidFramesAndLimits(t *testing.T) {
	endpoint := serve(t, server.New(&server.Options{MaxMessageSizeBytes: 64}))
	for _, tc := range []struct {
		typ    websocket.MessageType
		data   []byte
		status websocket.StatusCode
	}{
		{websocket.MessageBinary, []byte("ping"), websocket.StatusUnsupportedData},
		{websocket.MessageText, []byte{0xff}, websocket.StatusInvalidFramePayloadData},
		{websocket.MessageText, make([]byte, 65), websocket.StatusMessageTooBig},
	} {
		ws := dial(t, endpoint)
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
		if err := ws.Write(ctx, tc.typ, tc.data); err != nil {
			cancel()
			t.Fatal(err)
		}
		_, _, err := ws.Read(ctx)
		cancel()
		if websocket.CloseStatus(err) != tc.status {
			t.Fatalf("expected %d: %v", tc.status, err)
		}
	}
}

func TestConfigurationAndBroadcastValidation(t *testing.T) {
	s := server.New(&server.Options{InvalidActionError: "missing", EnableCompression: true})
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"1","action":"not:registered"}`)
	expect(t, ws, `{"id":"1","error":"missing"}`)
	fn := func(context.Context, server.NoData) (int, error) { return 1, nil }
	server.Handle(s, "once", fn)
	for _, bad := range []func(){
		func() { server.New(&server.Options{MaxMessageSizeBytes: -1}) },
		func() { server.New(&server.Options{SendTimeout: -1}) },
		func() { server.New(&server.Options{BusyError: " "}) },
		func() { server.Handle(s, "", fn) },
		func() { server.Handle(s, "once", fn) },
		func() { server.Handle(s, "bad", fn, server.ActionOption(100)) },
		func() { server.All().ExceptConnection("x") },
		func() { server.ToGroup("g").ExceptSession("") },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Error("expected invalid configuration to panic")
				}
			}()
			bad()
		}()
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for _, err := range []error{
		s.Publish(ctx, server.All(), "a"),
		s.Publish(t.Context(), server.All(), ""),
		s.Publish(t.Context(), server.All(), "a", 1, 2),
		s.Publish(t.Context(), server.All(), "a", make(chan int)),
		s.Publish(t.Context(), server.ToSession(""), "a"),
		s.Publish(t.Context(), server.ToGroup(" "), "a"),
	} {
		if err == nil {
			t.Error("invalid publish accepted")
		}
	}
}

func TestTypedRequestsAndErrorIsolation(t *testing.T) {
	s := server.New(nil)
	server.Handle(s, "double", func(_ context.Context, n int) (int, error) { return n * 2, nil }, server.AllowAnonymous)
	server.Handle(s, "null", func(_ context.Context, n *int) (*int, error) { return n, nil }, server.AllowAnonymous)
	server.Handle(s, "error", func(_ context.Context, kind string) (any, error) {
		switch kind {
		case "panic":
			panic("secret")
		case "marshal":
			return make(chan int), nil
		case "public":
			return nil, server.Error("public", nil)
		default:
			return nil, errors.New("secret")
		}
	}, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	for _, pair := range [][2]string{
		{`{"id":"a","action":"double","data":"bad"}`, `{"id":"a","error":"darkws:error:invalid-request"}`},
		{`{"id":"a","action":"double","data":null}`, `{"id":"a","error":"darkws:error:invalid-request"}`},
		{`{"id":"a","action":"double"}`, `{"id":"a","error":"darkws:error:invalid-request"}`},
		{`{"id":"a","action":false}`, `{"id":"a","error":"darkws:error:invalid-request"}`},
		{`{"id":"a","action":"null","data":null}`, `{"id":"a","data":null}`},
		{`{"id":"a","action":"null"}`, `{"id":"a","data":null}`},
		{`{"id":"a","action":"error","data":"panic"}`, `{"id":"a","error":"darkws:error:request-failed"}`},
		{`{"id":"a","action":"error","data":"marshal"}`, `{"id":"a","error":"darkws:error:request-failed"}`},
		{`{"id":"a","action":"error","data":"other"}`, `{"id":"a","error":"darkws:error:request-failed"}`},
		{`{"id":"a","action":"error","data":"public"}`, `{"id":"a","error":"public","data":null}`},
		{`{"id":"a","action":"double","data":21}`, `{"id":"a","data":42}`},
	} {
		send(t, ws, pair[0])
		expect(t, ws, pair[1])
	}
	send(t, ws, "{")
	send(t, ws, `{"id":null,"action":"double"}`)
	send(t, ws, "ping")
	expect(t, ws, "pong")
}

func authenticate(_ context.Context, _ *http.Request, token string) (*server.Session, error) {
	switch token {
	case "", "bad":
		return nil, nil
	case "error":
		return nil, errors.New("secret")
	case "panic":
		panic("secret")
	case "invalid":
		return &server.Session{}, nil
	}
	return &server.Session{ID: token, Groups: []string{"team", "room"}}, nil
}

func TestSessionSnapshotAndOutOfOrderReplies(t *testing.T) {
	s := server.New(&server.Options{Authenticate: authenticate})
	release := make(chan struct{})
	server.Handle(s, "who", func(ctx context.Context, block bool) (string, error) {
		if block {
			select {
			case <-release:
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return server.SessionFromContext(ctx).ID, nil
	})
	ws := dial(t, serve(t, s)+"?token=first")
	send(t, ws, `{"id":"1","action":"who","data":true}`)
	send(t, ws, "auth:second")
	expect(t, ws, "auth:success")
	send(t, ws, `{"id":"2","action":"who","data":false}`)
	expect(t, ws, `{"id":"2","data":"second"}`)
	send(t, ws, "auth:bad")
	expect(t, ws, "auth:failed")
	send(t, ws, `{"id":"3","action":"who","data":false}`)
	expect(t, ws, `{"id":"3","error":"darkws:error:authorization-required"}`)
	close(release)
	expect(t, ws, `{"id":"1","data":"first"}`)
}

func TestQueueBusyHeartbeatAndCancellation(t *testing.T) {
	s := server.New(&server.Options{MaxConcurrentRequestsPerConnection: 1, RequestQueueTimeout: 100 * time.Millisecond})
	canceled := make(chan struct{})
	server.Handle(s, "wait", func(ctx context.Context, _ server.NoData) (int, error) {
		<-ctx.Done()
		close(canceled)
		return 0, ctx.Err()
	}, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"1","action":"wait"}`)
	send(t, ws, `{"id":"2","action":"wait"}`)
	send(t, ws, "ping")
	expect(t, ws, "pong")
	send(t, ws, `{"id":"3","action":"wait"}`)
	expect(t, ws, `{"id":"3","error":"darkws:error:busy"}`)
	ws.CloseNow()
	select {
	case <-canceled:
	case <-time.After(3 * time.Second):
		t.Fatal("handler did not observe disconnect")
	}
}

func TestBroadcastTargetsAndExclusions(t *testing.T) {
	s := server.New(&server.Options{Authenticate: authenticate})
	server.Handle(s, "id", func(ctx context.Context, _ server.NoData) (string, error) { return server.ConnectionID(ctx), nil }, server.AllowAnonymous)
	endpoint := serve(t, s)
	sockets := []*websocket.Conn{}
	ids := []string{}
	for _, token := range []string{"a", "a", "b", ""} {
		ws := dial(t, endpoint+"?token="+token)
		send(t, ws, `{"id":"1","action":"id"}`)
		var r struct{ Data string }
		if err := json.Unmarshal([]byte(receive(t, ws)), &r); err != nil || r.Data == "" {
			t.Fatal("missing connection id")
		}
		ids = append(ids, r.Data)
		sockets = append(sockets, ws)
	}
	for i, tc := range []struct {
		target     server.BroadcastTarget
		recipients string
	}{
		{server.All(), "0123"},
		{server.ToSession("a"), "01"},
		{server.ToConnection(ids[3]), "3"},
		{server.ToGroup("team"), "012"},
		{server.ToGroups("room", "team", "team").ExceptSession("b").ExceptConnection(ids[1]), "0"},
		{server.ToGroups(), ""},
	} {
		if err := s.Publish(t.Context(), tc.target, "changed", nil); err != nil {
			t.Fatal(err)
		}
		if err := s.Publish(t.Context(), server.All(), "marker"); err != nil {
			t.Fatal(err)
		}
		for n, ws := range sockets {
			if strings.Contains(tc.recipients, fmt.Sprint(n)) {
				expect(t, ws, `{"id":"@","action":"changed","data":null}`)
			}
			t.Logf("case %d, socket %d", i, n)
			expect(t, ws, `{"id":"@","action":"marker"}`)
		}
	}
}
