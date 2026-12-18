package testing_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/client"
	"github.com/Bobsans/DarkWS/go/v5/server"
	dwtest "github.com/Bobsans/DarkWS/go/v5/testing"
)

func recipient(t *testing.T, h *dwtest.Host, s *server.Session) *dwtest.Connection {
	t.Helper()
	c, err := h.CreateConnection(s)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestInvokeUsesRealPipeline(t *testing.T) {
	type scopeKey struct{}
	h := dwtest.NewHost(&server.Options{
		InvalidRequestError: "invalid", InvalidActionError: "missing", AuthorizationRequiredError: "auth", RequestFailedError: "failed",
		Authenticate: func(context.Context, *http.Request, string) (*server.Session, error) {
			t.Error("unexpected upgrade")
			return nil, nil
		},
	})
	defer h.Close()
	s := h.Server
	s.AddConnectionHooks(server.ConnectionHooks{OnOpen: func(context.Context) error { t.Error("unexpected hook"); return nil }})
	var events []string
	s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
		events = append(events, "request")
		return next(ctx)
	})
	s.AddScopeInitializer(func(ctx context.Context) (context.Context, error) {
		events = append(events, "scope")
		req, _ := server.RequestFromContext(ctx)
		return context.WithValue(ctx, scopeKey{}, req.RequestID), nil
	})
	s.AddActionFilter(func(ctx context.Context, r server.ActionContext, next server.Next) (any, error) {
		events = append(events, "filter")
		if r.RequestID == "deny" {
			return nil, server.Error("blocked", 42)
		}
		return next(ctx)
	})
	server.Handle(s, "twice", func(ctx context.Context, n int) (int, error) {
		events = append(events, "handler")
		req, _ := server.RequestFromContext(ctx)
		if req.RequestID != ctx.Value(scopeKey{}) || req.Session.ID != "alice" {
			t.Error("context lost")
		}
		switch n {
		case -1:
			panic("private")
		case -2:
			return 0, errors.New("private")
		}
		return n * 2, nil
	})
	conn := recipient(t, h, &server.Session{ID: "alice"})
	guest := recipient(t, h, nil)
	n, err := dwtest.Request[int](t.Context(), conn, "twice", 21)
	if err != nil || n != 42 || !slices.Equal(events, []string{"request", "scope", "filter", "handler"}) {
		t.Fatalf("%d %v %v", n, err, events)
	}
	for _, tc := range []struct {
		conn       *dwtest.Connection
		id, action string
		input      any
		code       string
		count      int
	}{
		{guest, "a", "twice", 42, "auth", 1},
		{conn, "b", "absent", 42, "missing", 1},
		{conn, "c", "twice", "wrong", "invalid", 1},
		{conn, "deny", "twice", 42, "blocked", 3},
		{conn, "p", "twice", -1, "failed", 4},
		{conn, "e", "twice", -2, "failed", 4},
		{conn, "@", "twice", 42, "invalid", 0},
		{conn, "@auth", "twice", 42, "invalid", 0},
	} {
		events = nil
		r, err := h.Invoke(t.Context(), tc.conn, tc.id, tc.action, tc.input)
		if err != nil || r.Error != tc.code || len(events) != tc.count {
			t.Fatalf("%s: %+v %v %v", tc.id, r, err, events)
		}
		if tc.count == 0 && r.ID != "" {
			t.Fatal("reserved id echoed")
		}
	}
	var rejected *client.ResponseError
	if _, err := dwtest.Request[int](t.Context(), guest, "twice", 1); !errors.As(err, &rejected) || rejected.Code != "auth" || rejected.Action != "twice" || rejected.RequestID == "" {
		t.Fatal(err)
	}
}

func TestBroadcastAndSnapshotIsolation(t *testing.T) {
	h := dwtest.NewHost(nil)
	defer h.Close()
	session := &server.Session{ID: "alice", Groups: []string{"red", "blue"}}
	me := recipient(t, h, session)
	tab := recipient(t, h, session)
	other := recipient(t, h, &server.Session{ID: "bob", Groups: []string{"blue"}})
	guest := recipient(t, h, nil)
	session.Groups[0] = "changed"
	server.Handle(h.Server, "emit", func(ctx context.Context, _ server.NoData) (*int, error) {
		if err := h.Server.Publish(ctx, server.Self(ctx), "private", 7); err != nil {
			return nil, err
		}
		if err := h.Server.Publish(ctx, server.ToGroups("red", "blue").ExceptConnection(server.ConnectionID(ctx)), "update", nil); err != nil {
			return nil, err
		}
		return nil, h.Server.Publish(ctx, server.ToGroup("missing"), "nobody")
	})
	reply, err := h.Request(t.Context(), me, "emit")
	if err != nil || reply.Error != "" || reply.ID == "" || string(reply.Data) != "null" {
		t.Fatalf("reply: %+v %v", reply, err)
	}
	sent := me.SentMessages()
	if len(sent) != 2 || string(sent[0]) != `{"id":"@","action":"private","data":7}` || len(guest.SentMessages()) != 0 {
		t.Fatal("wrong delivery")
	}
	for _, peer := range []*dwtest.Connection{tab, other} {
		messages := peer.SentMessages()
		if len(messages) != 1 || string(messages[0]) != `{"id":"@","action":"update","data":null}` {
			t.Fatal(messages)
		}
	}
	published := h.Broadcasts()
	if len(published) != 3 || published[0].Target.ID() != me.ID() || published[1].Target.Exclusions().ConnectionID != me.ID() || published[2].Data != nil {
		t.Fatal(published)
	}
	sent[0][0] = '!'
	published[0].Data[0] = '!'
	if me.SentMessages()[0][0] != '{' || string(h.Broadcasts()[0].Data) != "7" {
		t.Fatal("capture mutated")
	}
}

func TestConcurrentCallsUseUniqueIDs(t *testing.T) {
	h := dwtest.NewHost(nil)
	defer h.Close()
	c := recipient(t, h, nil)
	server.Handle(h.Server, "echo", func(ctx context.Context, n int) (int, error) {
		return n, h.Server.Publish(ctx, server.Self(ctx), "event", n)
	}, server.AllowAnonymous)
	results := make(chan dwtest.Response, 48)
	for i := range cap(results) {
		go func() {
			r, err := h.Request(t.Context(), c, "echo", i)
			if err != nil || string(r.Data) != strconv.Itoa(i) {
				t.Errorf("call %d: %+v, %v", i, r, err)
			}
			results <- r
		}()
	}
	ids := map[string]bool{}
	for range cap(results) {
		r := <-results
		if r.ID == "" || ids[r.ID] {
			t.Fatal("response mismatch")
		}
		ids[r.ID] = true
	}
	if len(c.SentMessages()) != 96 || len(h.Broadcasts()) != 48 {
		t.Fatal("missing captures")
	}
}

func TestDirectScopeAndConnectionLifetime(t *testing.T) {
	h := dwtest.NewHost(nil)
	defer h.Close()
	other := dwtest.NewHost(nil)
	defer other.Close()
	req := httptest.NewRequest(http.MethodGet, "/custom", nil)
	c, err := h.CreateConnection(&server.Session{ID: "user"}, req)
	if err != nil {
		t.Fatal(err)
	}
	req.URL.Path = "/modified"
	ctx, release, err := h.CreateScope(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	defer release()
	if server.SessionFromContext(ctx).ID != "user" || server.ConnectionID(ctx) != c.ID() || server.UpgradeRequest(ctx).URL.Path != "/custom" {
		t.Fatal("scope mismatch")
	}
	if _, ok := server.ActionFromContext(ctx); ok {
		t.Fatal("unexpected action scope")
	}
	if _, err := other.Request(ctx, c, "action"); err == nil {
		t.Fatal("foreign connection accepted")
	}
	if _, _, err := other.CreateScope(ctx, c); err == nil {
		t.Fatal("foreign scope accepted")
	}
	if err := h.Server.Publish(ctx, server.Self(ctx), "hello"); err != nil {
		t.Fatal(err)
	}
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("scope still active")
	}
	if c.IsOpen() || len(c.SentMessages()) != 1 {
		t.Fatal("closed connection state")
	}
	if _, err := h.Request(t.Context(), c, "action"); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
	if err := h.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := h.CreateConnection(nil); !errors.Is(err, http.ErrServerClosed) {
		t.Fatal(err)
	}
}

func TestCancellationAndValidation(t *testing.T) {
	h := dwtest.NewHost(nil)
	defer h.Close()
	c := recipient(t, h, nil)
	started := make(chan struct{})
	server.Handle(h.Server, "wait", func(ctx context.Context, _ server.NoData) (server.NoData, error) {
		close(started)
		<-ctx.Done()
		return server.NoData{}, ctx.Err()
	}, server.AllowAnonymous)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := h.Request(ctx, c, "wait"); done <- err }()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("handler did not start")
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) || len(c.SentMessages()) != 0 {
		t.Fatal(err)
	}
	if _, err := h.Request(ctx, c, "x"); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := h.Request(t.Context(), c, "x", 1, 2); err == nil {
		t.Fatal("extra payload")
	}
	if _, err := h.Request(t.Context(), c, "x", make(chan int)); err == nil {
		t.Fatal("unserializable payload")
	}
	if _, err := h.CreateConnection(nil, nil, nil); err == nil {
		t.Fatal("extra HTTP request")
	}
	if _, err := h.CreateConnection(&server.Session{}); err == nil {
		t.Fatal("empty session")
	}
	if _, err := dwtest.Request[int](t.Context(), nil, "x"); err == nil {
		t.Fatal("nil connection")
	}
	server.Handle(h.Server, "empty", func(context.Context, server.NoData) (server.NoData, error) { return server.NoData{}, nil }, server.AllowAnonymous)
	if _, err := dwtest.Request[int](t.Context(), c, "empty"); !errors.Is(err, client.ErrNoData) {
		t.Fatal(err)
	}
	server.Handle(h.Server, "raw", func(_ context.Context, v json.RawMessage) (string, error) { return string(v), nil }, server.AllowAnonymous)
	for _, tc := range []struct {
		args []any
		want string
	}{{nil, ""}, {[]any{nil}, "null"}} {
		got, err := dwtest.Request[string](t.Context(), c, "raw", tc.args...)
		if err != nil || got != tc.want {
			t.Fatal(got, err)
		}
	}
}
