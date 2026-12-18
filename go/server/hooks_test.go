package server_test

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/server"
	"github.com/coder/websocket"
)

func sessionID(s *server.Session) string {
	if s == nil {
		return "-"
	}
	return s.ID
}

func TestConnectionHookOrderAndSessionChanges(t *testing.T) {
	for _, keep := range []bool{false, true} {
		t.Run(fmt.Sprintf("keep=%t", keep), func(t *testing.T) {
			s := server.New(&server.Options{Authenticate: authenticate, KeepSessionOnFailedAuthentication: keep})
			events := make(chan string, 20)
			var id string
			s.AddConnectionHooks(server.ConnectionHooks{
				OnOpen: func(ctx context.Context) error {
					id = server.ConnectionID(ctx)
					if _, ok := server.RequestFromContext(ctx); ok || id == "" || server.UpgradeRequest(ctx).URL.Query().Get("token") != "alice" {
						return errors.New("bad hook context")
					}
					events <- "open:" + sessionID(server.SessionFromContext(ctx))
					return s.Publish(ctx, server.Self(ctx), "connected")
				},
				OnAuthenticated: func(ctx context.Context, previous *server.Session) error {
					if server.ConnectionID(ctx) != id {
						return errors.New("connection changed")
					}
					if _, ok := server.ActionFromContext(ctx); ok {
						return errors.New("unexpected action")
					}
					events <- sessionID(previous) + "->" + sessionID(server.SessionFromContext(ctx))
					if previous != nil {
						previous.ID = "mutated"
					}
					return s.Publish(ctx, server.Self(ctx), "session")
				},
				OnClose: func(ctx context.Context) error {
					if _, ok := ctx.Deadline(); !ok || ctx.Err() != nil || server.ConnectionID(ctx) != id {
						events <- "invalid close context"
					}
					events <- "close:" + sessionID(server.SessionFromContext(ctx))
					panic("close failure")
				},
			})
			s.AddConnectionHooks(server.ConnectionHooks{
				OnAuthenticated: func(ctx context.Context, previous *server.Session) error {
					events <- "previous:" + sessionID(previous)
					return nil
				},
				OnClose: func(ctx context.Context) error { events <- "closed"; return nil },
			})
			ws := dial(t, serve(t, s)+"?token=alice")
			check := func(want string) {
				t.Helper()
				if got := waitFor(t, events); got != want {
					t.Fatalf("got %s, expected %s", got, want)
				}
			}
			expect(t, ws, `{"id":"@","action":"connected"}`)
			check("open:alice")
			send(t, ws, "auth:bob")
			expect(t, ws, `{"id":"@","action":"session"}`)
			expect(t, ws, "auth:success")
			check("alice->bob")
			check("previous:alice")
			send(t, ws, "auth:bad")
			previous := "bob"
			if !keep {
				expect(t, ws, `{"id":"@","action":"session"}`)
				check("bob->-")
				check("previous:bob")
				previous = "-"
			}
			expect(t, ws, "auth:failed")
			send(t, ws, "logout")
			expect(t, ws, `{"id":"@","action":"session"}`)
			expect(t, ws, "logout:success")
			check(previous + "->-")
			check("previous:" + previous)
			ws.CloseNow()
			check("close:-")
			check("closed")
		})
	}
}

func TestHookFailureAbortsWithoutFalseAcknowledgement(t *testing.T) {
	for _, openFailure := range []bool{true, false} {
		t.Run(fmt.Sprint(openFailure), func(t *testing.T) {
			s := server.New(&server.Options{Authenticate: authenticate})
			closed := make(chan struct{})
			s.AddConnectionHooks(server.ConnectionHooks{
				OnOpen: func(context.Context) error {
					if openFailure {
						return errors.New("private reason")
					}
					return nil
				},
				OnAuthenticated: func(context.Context, *server.Session) error { panic("private reason") },
				OnClose:         func(context.Context) error { close(closed); return nil },
			})
			ws := dial(t, serve(t, s))
			if !openFailure {
				send(t, ws, "auth:a")
			}
			waitFor(t, closed)
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			_, _, err := ws.Read(ctx)
			if err == nil || ctx.Err() != nil {
				t.Fatalf("expected connection shutdown, got %v", err)
			}
		})
	}
}

func TestCloseHookFollowsCanceledActionsAndHonorsDeadline(t *testing.T) {
	s := server.New(&server.Options{ShutdownTimeout: 150 * time.Millisecond})
	entered := make(chan struct{})
	drained := make(chan struct{})
	closed := make(chan error, 1)
	server.Handle(s, "block", func(ctx context.Context, _ server.NoData) (server.NoData, error) {
		close(entered)
		<-ctx.Done()
		close(drained)
		return server.NoData{}, ctx.Err()
	}, server.AllowAnonymous)
	s.AddConnectionHooks(server.ConnectionHooks{OnClose: func(ctx context.Context) error {
		select {
		case <-drained:
		default:
			closed <- errors.New("action not drained")
			return nil
		}
		<-ctx.Done()
		closed <- ctx.Err()
		return nil
	}})
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"x","action":"block"}`)
	waitFor(t, entered)
	ws.Close(websocket.StatusNormalClosure, "")
	if err := waitFor(t, closed); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal(err)
	}
}

func TestInFlightFilterKeepsSessionAndMetadata(t *testing.T) {
	s := server.New(&server.Options{Authenticate: authenticate})
	started := make(chan struct{})
	release := make(chan struct{})
	s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
		if r.RequestID == "old" {
			close(started)
			select {
			case <-release:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		return next(ctx)
	})
	server.Handle(s, "who", func(ctx context.Context, _ server.NoData) (string, error) {
		a, _ := server.ActionFromContext(ctx)
		return a.Session.ID + ":" + a.Action.Metadata.(string), nil
	})
	s.SetActionMetadata("who", "v1")
	ws := dial(t, serve(t, s)+"?token=alice")
	send(t, ws, `{"id":"old","action":"who"}`)
	waitFor(t, started)
	s.SetActionMetadata("who", "v2")
	send(t, ws, "auth:bob")
	expect(t, ws, "auth:success")
	send(t, ws, `{"id":"new","action":"who"}`)
	expect(t, ws, `{"id":"new","data":"bob:v2"}`)
	close(release)
	expect(t, ws, `{"id":"old","data":"alice:v1"}`)
}

func TestBusyRequestsDoNotEnterFilters(t *testing.T) {
	var count atomic.Int32
	s := server.New(&server.Options{MaxConcurrentRequestsPerConnection: 1, RequestQueueTimeout: 60 * time.Millisecond})
	s.AddRequestFilter(func(ctx context.Context, r server.RequestContext, next server.Next) (any, error) {
		count.Add(1)
		return next(ctx)
	})
	server.Handle(s, "wait", func(ctx context.Context, _ server.NoData) (int, error) {
		<-ctx.Done()
		return 0, ctx.Err()
	}, server.AllowAnonymous)
	ws := dial(t, serve(t, s))
	send(t, ws, `{"id":"1","action":"wait"}`)
	send(t, ws, `{"id":"2","action":"wait"}`)
	send(t, ws, `{"id":"3","action":"wait"}`)
	expect(t, ws, `{"id":"3","error":"darkws:error:busy"}`)
	if count.Load() != 1 {
		t.Fatal(count.Load())
	}
}
