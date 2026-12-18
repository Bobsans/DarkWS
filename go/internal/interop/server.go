// Package interop provides the same test actions as the ASP.NET Core fixtures.
package interop

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/Bobsans/DarkWS/go/v5/server"
)

// New creates a test-only server for loopback use.
func New() *server.Server {
	s := server.New(&server.Options{
		// Both client suites send a burst of 24 requests to verify correlation.
		MaxConcurrentRequestsPerConnection: 24,
		Authenticate: func(_ context.Context, _ *http.Request, token string) (*server.Session, error) {
			if token == "valid" || token == "first" {
				return &server.Session{ID: "test", Groups: []string{"team", "room"}}, nil
			}
			return nil, nil
		},
	})
	server.Handle(s, "echo:value", func(_ context.Context, data json.RawMessage) (json.RawMessage, error) {
		return data, nil
	}, server.AllowAnonymous)
	server.Handle(s, "echo:empty", func(context.Context, server.NoData) (server.NoData, error) {
		return server.NoData{}, nil
	}, server.AllowAnonymous)
	server.Handle(s, "echo:error", func(context.Context, server.NoData) (int, error) {
		return 0, server.Error("test:rejected", 7)
	}, server.AllowAnonymous)
	server.Handle(s, "echo:notify", func(ctx context.Context, _ server.NoData) (server.NoData, error) {
		return server.NoData{}, s.Publish(ctx, server.Self(ctx), "changed", map[string]int{"value": 11})
	}, server.AllowAnonymous)
	server.Handle(s, "echo:disconnect", func(ctx context.Context, _ server.NoData) (server.NoData, error) {
		s.Disconnect(server.ConnectionID(ctx))
		return server.NoData{}, nil
	}, server.AllowAnonymous)
	server.Handle(s, "echo:recover", func(ctx context.Context, _ server.NoData) (int, error) {
		if server.SessionFromContext(ctx) == nil {
			s.Disconnect(server.ConnectionID(ctx))
		}
		return 42, nil
	}, server.AllowAnonymous)
	server.Handle(s, "private:value", func(context.Context, server.NoData) (int, error) { return 123, nil })
	server.Handle(s, "private:publish", func(ctx context.Context, value int) (server.NoData, error) {
		target := server.ToGroups("room", "team").ExceptConnection(server.ConnectionID(ctx))
		return server.NoData{}, s.Publish(ctx, target, "room:changed", value)
	})
	s.SetActionMetadata("private:publish", "positive")
	s.AddActionFilter(func(ctx context.Context, action server.ActionContext, next server.Next) (any, error) {
		if action.Action.Metadata == "positive" && action.Payload.(int) <= 0 {
			return nil, server.Error("test:positive-required", action.Payload)
		}
		return next(ctx)
	})
	server.Handle(s, "public:get", func(context.Context, server.NoData) (string, error) { return "public result", nil }, server.AllowAnonymous)
	server.Handle(s, "test:get", func(context.Context, server.NoData) (string, error) { return "simple get result", nil })
	server.Handle(s, "test:controlled-error", func(context.Context, server.NoData) (int, error) { return 0, server.Error("rejected", 42) })
	server.Handle(s, "test:broadcast", func(ctx context.Context, action string) (server.NoData, error) {
		return server.NoData{}, s.Publish(ctx, server.Self(ctx), action)
	})
	return s
}
