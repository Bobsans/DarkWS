package server_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/server"
)

// A third-party transport can operate entirely on public, typed messages.
type typedBus struct {
	listen    func(context.Context, server.BroadcastMessage) error
	published []server.BroadcastMessage
	closed    bool
}

func (b *typedBus) Publish(ctx context.Context, m server.BroadcastMessage) error {
	b.published = append(b.published, m)
	if len(b.published) > 1 {
		return errors.New("publication loop")
	}
	return b.listen(ctx, m)
}
func (b *typedBus) Subscribe(_ context.Context, fn func(context.Context, server.BroadcastMessage) error) (io.Closer, error) {
	b.listen = fn
	return b, nil
}
func (b *typedBus) Close() error { b.closed = true; return nil }

func TestMessageBackplanePublicContract(t *testing.T) {
	s := registryServer()
	b := new(typedBus)
	ctx := t.Context()
	if err := s.UseMessageBackplane(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.UseMessageBackplane(ctx, b); err == nil {
		t.Fatal("duplicate subscription")
	}
	ws := dial(t, serve(t, s)+"?token=alice")
	id := identify(t, ws)
	if err := s.Publish(ctx, server.ToConnection(id), "direct"); err != nil {
		t.Fatal(err)
	}
	expect(t, ws, `{"id":"@","action":"direct"}`)
	target := server.ToGroups("room", "team", "room").ExceptSession("bob").ExceptConnection("other")
	if err := s.Publish(ctx, target, "update", nil); err != nil {
		t.Fatal(err)
	}
	expect(t, ws, `{"id":"@","action":"update","data":null}`)
	if len(b.published) != 1 {
		t.Fatal("expected exactly one backplane publication")
	}
	m := b.published[0]
	if m.Target.Type() != server.TargetGroups || m.Target.ID() != "" || m.Action != "update" || string(m.Data) != "null" {
		t.Fatal(m)
	}
	if !slices.Equal(m.Target.Groups(), []string{"room", "team"}) || m.Target.Exclusions() != (server.BroadcastExclusion{ConnectionID: "other", SessionID: "bob"}) {
		t.Fatal("incorrect routing")
	}
	m.Target.Groups()[0] = "changed"
	if m.Target.Groups()[0] != "room" {
		t.Fatal("mutable target")
	}
	if err := b.listen(ctx, server.BroadcastMessage{Action: "invalid"}); !errors.Is(err, server.ErrInvalidBroadcast) {
		t.Fatal(err)
	}
	if err := b.listen(ctx, server.BroadcastMessage{Target: server.All(), Action: "valid"}); err != nil {
		t.Fatal(err)
	}
	expect(t, ws, `{"id":"@","action":"valid"}`)
	stats := s.Stats()
	if stats.Broadcasts != 2 || stats.Deliveries != 3 || stats.BackplaneReceived != 2 || stats.InvalidBroadcasts != 1 {
		t.Fatalf("stats: %+v", stats)
	}
	if err := s.Close(); err != nil || !b.closed {
		t.Fatal("subscription leaked")
	}
}

func TestPublicMessageValidation(t *testing.T) {
	for _, m := range []server.BroadcastMessage{
		{Action: "bad"}, {Target: server.All(), Action: " "},
		{Target: server.ToConnection(" "), Action: "x"},
		{Target: server.ToSession(""), Action: "x"},
		{Target: server.ToGroups("a", ""), Action: "x"},
		{Target: server.All(), Action: "x", Data: json.RawMessage("bad json")},
		{Target: server.ToGroup("a"), Action: "x", Data: json.RawMessage{}},
	} {
		if _, err := json.Marshal(m); !errors.Is(err, server.ErrInvalidBroadcast) {
			t.Fatalf("invalid message: %+v, %v", m, err)
		}
	}
	original := server.BroadcastMessage{Target: server.ToGroup("room").ExceptConnection("one"), Action: "changed"}
	if err := json.Unmarshal([]byte(`{"target":null,"targetId":null,"action":"bad"}`), &original); !errors.Is(err, server.ErrInvalidBroadcast) {
		t.Fatal(err)
	}
	if original.Target.Type() != server.TargetGroups || original.Action != "changed" {
		t.Fatal("failed decode mutated destination")
	}
}

type brokenLog struct{ slog.Handler }

func (brokenLog) Enabled(context.Context, slog.Level) bool  { return true }
func (brokenLog) Handle(context.Context, slog.Record) error { panic("broken log sink") }

func TestLoggingFailureDoesNotBreakTransport(t *testing.T) {
	s := server.New(&server.Options{Logger: slog.New(brokenLog{})})
	server.Handle(s, "answer", func(context.Context, server.NoData) (int, error) { return 42, nil }, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"a","action":"answer"}`)
	expect(t, ws, `{"id":"a","data":42}`)
	if s.Stats().Completed != 1 {
		t.Fatal(s.Stats())
	}
}

func TestServerStatsAndSafeDiagnostics(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug}))
	s := server.New(&server.Options{Logger: logger, Authenticate: func(ctx context.Context, r *http.Request, token string) (*server.Session, error) {
		if token == "marker-auth" {
			return nil, errors.New("marker-private")
		}
		return nil, nil
	}})
	s.AddConnectionHooks(server.ConnectionHooks{OnClose: func(context.Context) error { return errors.New("marker-close") }})
	server.Handle(s, "private", func(context.Context, server.NoData) (int, error) { return 1, nil })
	server.Handle(s, "read", func(_ context.Context, input string) (any, error) {
		switch input {
		case "marker-data":
			if s.Stats().ActiveRequests != 1 {
				t.Error("active request not counted")
			}
			// A trivial handler can start and finish in the same Windows clock tick.
			time.Sleep(25 * time.Millisecond)
		case "marker-panic":
			panic(input)
		case "marker-error":
			return nil, errors.New(input)
		case "marker-code":
			return nil, server.Error(input, "marker-details")
		case "marker-encode":
			return make(chan int), nil
		}
		return input, nil
	}, server.AllowAnonymous)
	ws := dial(t, serve(t, s)+"?token=marker-query")
	send(t, ws, "auth:marker-auth")
	expect(t, ws, "auth:failed")
	send(t, ws, `{"id":"marker-malformed"}`)
	expect(t, ws, `{"id":"marker-malformed","error":"darkws:error:invalid-request"}`)
	for _, req := range []string{
		`{"id":"marker-id","action":"read","data":"marker-data"}`,
		`{"id":"2","action":"private"}`,
		`{"id":"3","action":"marker-action"}`,
		`{"id":"4","action":"read","data":42}`,
		`{"id":"5","action":"read","data":"marker-code"}`,
		`{"id":"6","action":"read","data":"marker-error"}`,
		`{"id":"7","action":"read","data":"marker-panic"}`,
		`{"id":"8","action":"read","data":"marker-encode"}`,
	} {
		send(t, ws, req)
		receive(t, ws)
	}
	if got := s.Stats(); got.ActiveConnections != 1 || got.Requests != 8 || got.Completed != 1 || got.Rejected != 4 || got.Failed != 3 || got.Malformed != 1 || got.ActiveRequests != 0 || got.RequestDuration <= 0 || got.AuthenticationErrors != 1 || got.AuthenticationRejections != 1 {
		t.Fatalf("%+v", got)
	}
	ws.CloseNow()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if got := s.Stats(); got.ActiveConnections != 0 || got.ConnectionsOpened != 1 || got.ConnectionsClosed != 1 || got.HookErrors != 1 {
		t.Fatal(got)
	}
	if strings.Contains(logs.String(), "marker-") {
		t.Fatal("sensitive request content in logs")
	}
	for _, expected := range []string{"darkws.request", "authorization_required", "invalid_action", "invalid_request", "failed", "panic", "encode_error", "completed", "darkws.hook.failed", "darkws.authentication.failed", "duration"} {
		if !strings.Contains(logs.String(), expected) {
			t.Error("missing event", expected)
		}
	}
}
