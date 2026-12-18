package server_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/server"
)

func waitFor[T any](t *testing.T, events <-chan T) T {
	t.Helper()
	select {
	case v := <-events:
		return v
	case <-time.After(4 * time.Second):
		t.Fatal("timed out waiting for server callback")
		panic("unreachable")
	}
}

func TestPipelineOrderAndContext(t *testing.T) {
	type requestKey struct{}
	type scopeKey struct{}
	type input struct {
		Value int `json:"value"`
	}
	type policy struct{ Role string }
	s := server.New(&server.Options{Authenticate: authenticate})
	events := make(chan string, 16)
	finished := make(chan context.Context, 1)
	for _, name := range []string{"outer", "inner"} {
		s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
			events <- name + ":request"
			if r.RequestID != "abc" || r.ActionName != "math:double" || r.Action == nil || r.Action.Name != r.ActionName || r.Action.AllowAnonymous ||
				r.Action.InputType != reflect.TypeFor[input]() || r.Action.OutputType != reflect.TypeFor[int]() || r.Action.Metadata != (policy{"editor"}) ||
				r.ConnectionID == "" || r.Session.ID != "alice" || string(r.RawPayload) != `{"value":21}` {
				t.Errorf("request: %+v", r)
			}
			if _, ok := server.ActionFromContext(ctx); ok {
				t.Error("premature binding")
			}
			// Filters may retain or edit their own copy without changing dispatch.
			r.RawPayload[0] = '!'
			r.Session.ID = "other"
			r.Session.Groups[0] = "other"
			r.Action.Name = "changed"
			if name == "outer" {
				ctx = context.WithValue(ctx, requestKey{}, r.RequestID)
			}
			v, err := next(ctx)
			events <- name + ":request-return"
			return v, err
		})
		s.AddScopeInitializer(func(ctx context.Context) (context.Context, error) {
			events <- name + ":init"
			a, ok := server.ActionFromContext(ctx)
			if !ok || a.Payload != (input{21}) || ctx.Value(requestKey{}) != "abc" {
				t.Error("missing action or request context")
			}
			if name == "inner" && ctx.Value(scopeKey{}) != "outer" {
				t.Error("bad initializer order")
			}
			return context.WithValue(ctx, scopeKey{}, name), nil
		})
		s.AddActionFilter(func(ctx context.Context, a server.ActionContext, next server.Next) (any, error) {
			events <- name + ":action"
			if a.Payload != (input{21}) || a.RequestID != "abc" || a.Session.ID != "alice" || ctx.Value(scopeKey{}) != "inner" {
				t.Errorf("action: %+v", a)
			}
			v, err := next(ctx)
			events <- name + ":action-return"
			return v, err
		})
	}
	server.Handle(s, "math:double", func(ctx context.Context, in input) (int, error) {
		events <- "handler"
		finished <- ctx
		r, ok := server.RequestFromContext(ctx)
		if !ok || r.Action.Name != "math:double" || r.Session.Groups[0] != "team" || r.ConnectionID != server.ConnectionID(ctx) || ctx.Value(scopeKey{}) != "inner" {
			t.Error("incorrect context")
		}
		req := server.UpgradeRequest(ctx)
		if req.Context() != ctx || req.URL.Path != "/ws" || req.Header.Get("X-Test") != "original" {
			t.Error("missing upgrade")
		}
		req.Header.Set("X-Test", "modified")
		if server.UpgradeRequest(ctx).Header.Get("X-Test") != "original" {
			t.Error("shared header")
		}
		return in.Value * 2, nil
	})
	s.SetActionMetadata("math:double", policy{"editor"})
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		r.Header.Set("X-Test", "original")
		s.ServeHTTP(w, r)
	}))
	defer ts.Close()
	defer s.Close()
	ws := dial(t, "ws"+strings.TrimPrefix(ts.URL, "http")+"/ws?token=alice")
	send(t, ws, `{"id":"abc","action":"math:double","data":{"value":21}}`)
	expect(t, ws, `{"id":"abc","data":42}`)
	scope := waitFor(t, finished)
	waitFor(t, scope.Done())
	want := []string{"outer:request", "inner:request", "outer:init", "inner:init", "outer:action", "inner:action", "handler", "inner:action-return", "outer:action-return", "inner:request-return", "outer:request-return"}
	var got []string
	for range want {
		got = append(got, waitFor(t, events))
	}
	if !slices.Equal(got, want) {
		t.Fatalf("order: %v", got)
	}
}

func TestFiltersObserveRejectionsAndCanShortCircuit(t *testing.T) {
	s := server.New(&server.Options{InvalidActionError: "missing"})
	observed := make(chan string, 20)
	var initialized, filtered, handled atomic.Int32
	s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
		if (r.Action == nil) != (r.ActionName == "unknown") {
			t.Error("bad metadata")
		}
		if r.ActionName == "cached" {
			return "cached", nil
		}
		value, err := next(ctx)
		var public *server.ResponseError
		if errors.As(err, &public) {
			observed <- r.RequestID + ":" + public.Code
		} else if err != nil {
			observed <- r.RequestID + ":private"
		} else {
			observed <- r.RequestID + ":ok"
		}
		return value, err
	})
	s.AddScopeInitializer(func(ctx context.Context) (context.Context, error) {
		initialized.Add(1)
		r, _ := server.RequestFromContext(ctx)
		if r.RequestID == "init" {
			return nil, errors.New("private initializer")
		}
		return ctx, nil
	})
	s.AddActionFilter(func(ctx context.Context, a server.ActionContext, next server.Next) (any, error) {
		filtered.Add(1)
		switch a.RequestID {
		case "block":
			return nil, server.Error("blocked", 42)
		case "panic":
			panic("private filter")
		case "catch":
			if _, err := next(ctx); err != nil {
				return "caught", nil
			}
		}
		return next(ctx)
	})
	fn := func(_ context.Context, n int) (int, error) {
		handled.Add(1)
		if n == 0 {
			return 0, errors.New("private handler")
		}
		return n, nil
	}
	server.Handle(s, "private", fn)
	server.Handle(s, "public", fn, server.AllowAnonymous)
	server.Handle(s, "cached", fn, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"invalid","action":false}`)
	expect(t, ws, `{"id":"invalid","error":"darkws:error:invalid-request"}`)
	send(t, ws, `{"id":"@","action":"public"}`)
	expect(t, ws, `{"id":"","error":"darkws:error:invalid-request"}`)
	send(t, ws, `{"id":"skip","action":"cached"}`)
	expect(t, ws, `{"id":"skip","data":"cached"}`)
	for _, tc := range []struct{ id, action, data, result, seen string }{
		{"unknown", "unknown", "null", `"error":"missing"`, "missing"},
		{"denied", "private", "null", `"error":"darkws:error:authorization-required"`, server.AuthorizationRequired},
		{"bad", "public", "null", `"error":"darkws:error:invalid-request"`, server.InvalidRequest},
		{"init", "public", "1", `"error":"darkws:error:request-failed"`, "private"},
		{"block", "public", "1", `"error":"blocked","data":42`, "blocked"},
		{"catch", "public", "0", `"data":"caught"`, "ok"},
		{"good", "public", "1", `"data":1`, "ok"},
	} {
		send(t, ws, fmt.Sprintf(`{"id":%q,"action":%q,"data":%s}`, tc.id, tc.action, tc.data))
		expect(t, ws, fmt.Sprintf(`{"id":%q,%s}`, tc.id, tc.result))
		if event := waitFor(t, observed); event != tc.id+":"+tc.seen {
			t.Fatalf("unexpected request %s", event)
		}
	}
	send(t, ws, `{"id":"panic","action":"public","data":1}`)
	expect(t, ws, `{"id":"panic","error":"darkws:error:request-failed"}`)
	if initialized.Load() != 5 || filtered.Load() != 4 || handled.Load() != 2 {
		t.Fatalf("init %d filter %d handler %d", initialized.Load(), filtered.Load(), handled.Load())
	}
}

func TestNextCannotReplayOrEscapeItsRequest(t *testing.T) {
	s := server.New(nil)
	var calls atomic.Int32
	type saved struct {
		next server.Next
		ctx  context.Context
	}
	captured := make(chan saved, 1)
	s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
		switch r.RequestID {
		case "save":
			captured <- saved{next, ctx}
			return server.NoData{}, nil
		case "wrong":
			return next(context.Background())
		}
		value, err := next(ctx)
		if _, duplicate := next(ctx); duplicate == nil {
			t.Error("next allowed twice")
		}
		return value, err
	})
	s.AddActionFilter(func(ctx context.Context, a server.ActionContext, next server.Next) (any, error) {
		value, err := next(ctx)
		if _, duplicate := next(ctx); duplicate == nil {
			t.Error("action called twice")
		}
		return value, err
	})
	server.Handle(s, "run", func(context.Context, server.NoData) (int, error) { return int(calls.Add(1)), nil }, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"save","action":"run"}`)
	expect(t, ws, `{"id":"save"}`)
	old := waitFor(t, captured)
	if _, err := old.next(old.ctx); err == nil {
		t.Fatal("expired next succeeded")
	}
	send(t, ws, `{"id":"wrong","action":"run"}`)
	expect(t, ws, `{"id":"wrong","error":"darkws:error:request-failed"}`)
	send(t, ws, `{"id":"normal","action":"run"}`)
	expect(t, ws, `{"id":"normal","data":1}`)
	if calls.Load() != 1 {
		t.Fatal("handler invoked more than once")
	}
}
