package redis_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/client"
	darkredis "github.com/Bobsans/DarkWS/go/v5/redis"
	"github.com/Bobsans/DarkWS/go/v5/server"
	goredis "github.com/redis/go-redis/v9"
)

// The .NET fixture starts Kestrel and a disposable Redis container. Use six
// real WebSockets, including two tabs of each session on different servers.
func TestMixedCluster(t *testing.T) {
	dotnet := os.Getenv("DARKWS_TEST_ENDPOINT")
	channel := os.Getenv("DARKWS_TEST_CHANNEL")
	if dotnet == "" || channel == "" {
		t.Skip("run DarkWS.Redis.Test to start Kestrel and Redis")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	addr := net.JoinHostPort(os.Getenv("DARKWS_TEST_REDIS_HOST"), os.Getenv("DARKWS_TEST_REDIS_PORT"))
	rdb := goredis.NewClient(&goredis.Options{Addr: addr, MaxRetries: -1})
	defer rdb.Close()
	t.Run("subscription", func(t *testing.T) { checkSubscription(t, rdb, channel+":limits") })
	t.Run("self-unsubscribe", func(t *testing.T) { checkSelfUnsubscribe(t, rdb, channel+":self") })
	bp, err := darkredis.New(rdb, channel, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(&server.Options{Authenticate: func(_ context.Context, _ *http.Request, token string) (*server.Session, error) {
		groups := []string{"team", "room"}
		if token == "carol" {
			groups = []string{"outside"}
		}
		return &server.Session{ID: token, Groups: groups}, nil
	}})
	if err := s.UseMessageBackplane(ctx, server.AsMessageBackplane(bp)); err != nil {
		t.Fatal(err)
	}
	server.Handle(s, "cluster:id", func(ctx context.Context, _ server.NoData) (string, error) { return server.ConnectionID(ctx), nil })
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer s.Close()
	clients := map[string]*client.Client{}
	ids := map[string]string{}
	for node, url := range map[string]string{"net": dotnet, "go": "ws" + strings.TrimPrefix(ts.URL, "http")} {
		for _, user := range []string{"alice", "bob", "carol"} {
			name := node + "-" + user
			c, err := client.Dial(ctx, url+"?token="+user, &client.Options{DisableReconnect: true})
			if err != nil {
				t.Fatal(name, err)
			}
			defer c.Close()
			id, err := client.Request[string](ctx, c, "cluster:id")
			if err != nil || id == "" {
				t.Fatalf("%s identity: %q, %v", name, id, err)
			}
			clients[name], ids[name] = c, id
		}
	}

	// Observe the actual wire independently of both servers. A local connection
	// must bypass Redis, while a remote connection needs exactly one publication.
	monitor := rdb.Subscribe(ctx, channel)
	defer monitor.Close()
	if _, err := monitor.ReceiveTimeout(ctx, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	type delivery struct {
		name string
		sub  *client.Subscription
		want bool
		data []byte
	}
	var checks []delivery
	for _, from := range []string{"go", "net"} {
		other := "go"
		if from == "go" {
			other = "net"
		}
		remote := other + "-alice"
		local := from + "-alice"
		for _, tc := range []struct {
			label, kind, id string
			target          server.BroadcastTarget
			recipients      string
			data            []any
			wire            int
		}{
			{"everyone", "all", "", server.All(), "*", nil, 0},
			{"tabs", "session", "alice", server.ToSession("alice"), "go-alice net-alice", []any{nil}, 2},
			{"remote", "connection", ids[remote], server.ToConnection(ids[remote]), remote, []any{false}, 1},
			{"local", "connection", ids[local], server.ToConnection(ids[local]), local, []any{0}, -1},
			{"team", "group", "team", server.ToGroup("team"), "go-alice net-alice go-bob net-bob", []any{map[string]any{"display_name": "Привет ⚡", "n": 7}}, 3},
			{"union", "union", ids[local], server.ToGroups("team", "room", "team").ExceptConnection(ids[local]).ExceptSession("bob"), remote, []any{[]int{1, 2}}, 4},
			{"except", "exclude", "alice", server.ToGroup("team").ExceptSession("alice"), "go-bob net-bob", []any{"changed"}, 4},
			{"marker", "all", "", server.All(), "*", []any{"done"}, 0},
		} {
			action := from + ":" + tc.label
			args := map[string]any{"kind": tc.kind, "id": tc.id, "action": action}
			var data []byte
			if len(tc.data) != 0 {
				args["data"] = tc.data[0]
				data, _ = json.Marshal(tc.data[0])
			}
			for name, c := range clients {
				sub, err := c.Subscribe(action)
				if err != nil {
					t.Fatal(err)
				}
				defer sub.Close()
				checks = append(checks, delivery{action + " -> " + name, sub, tc.recipients == "*" || slices.Contains(strings.Fields(tc.recipients), name), data})
			}
			if from == "net" {
				_, err = clients[local].Call(ctx, "cluster:publish", args)
			} else {
				err = s.Publish(ctx, tc.target, action, tc.data...)
			}
			if err != nil {
				t.Fatalf("%s: %v", action, err)
			}
			if tc.wire >= 0 {
				msg, err := monitor.ReceiveTimeout(ctx, 5*time.Second)
				if err != nil {
					t.Fatal(err)
				}
				pub, ok := msg.(*goredis.Message)
				if !ok {
					t.Fatalf("expected Redis message, got %T", msg)
				}
				var received struct {
					Target *int
					Action string
				}
				if json.Unmarshal([]byte(pub.Payload), &received) != nil || received.Target == nil || *received.Target != tc.wire || received.Action != action {
					t.Fatalf("expected %s target %d, received %s", action, tc.wire, pub.Payload)
				}
			}
		}
	}
	for _, check := range checks {
		if !check.want {
			continue
		}
		select {
		case got, ok := <-check.sub.C:
			if !ok || !sameJSON(got, check.data) {
				t.Fatalf("%s: got %s (%v), want %s", check.name, got, check.sub.Err(), check.data)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("missing %s, stats %+v", check.name, bp.Stats())
		}
	}
	// Delivery workers can finish out of order. Check exclusions and duplicates
	// only after every positive delivery and an additional settling interval.
	time.Sleep(150 * time.Millisecond)
	for _, check := range checks {
		select {
		case msg := <-check.sub.C:
			t.Errorf("unexpected or repeated %s: %s", check.name, msg)
		default:
		}
	}
	if stats := bp.Stats(); stats.Received != 14 || stats.Published != 7 || stats.PublishErrors != 0 || stats.DeliveryErrors != 0 {
		t.Fatalf("unexpected Redis counters: %+v", stats)
	}
	// Change only the Go tab of a session spanning both servers. A group
	// publication from Kestrel must see the new membership without a login.
	registry := s.Connections()
	if len(registry.GetAll()) != 3 || len(registry.GetBySession("carol")) != 1 {
		t.Fatal("registry must be local to the Go instance")
	}
	carol, ok := registry.Find(ids["go-carol"])
	if !ok {
		t.Fatal("missing local connection")
	}
	carol.Session.Groups = []string{"updated"}
	if !registry.Refresh(carol) || len(registry.GetByGroup("outside")) != 0 {
		t.Fatal("refresh failed")
	}
	update, err := clients["go-carol"].Subscribe("refreshed")
	if err != nil {
		t.Fatal(err)
	}
	defer update.Close()
	if _, err := clients["net-alice"].Call(ctx, "cluster:publish", map[string]any{
		"kind": "group", "id": "updated", "action": "refreshed", "data": 42,
	}); err != nil {
		t.Fatal(err)
	}
	select {
	case got := <-update.C:
		if string(got) != "42" {
			t.Fatalf("expected 42, got %s", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Kestrel publication missed refreshed group")
	}
	if err := s.Shutdown(ctx); err != nil {
		t.Fatal(err)
	}
	if len(registry.GetAll()) != 0 || len(registry.GetByGroup("updated")) != 0 {
		t.Fatal("shutdown left stale connections")
	}
	if err := rdb.Ping(ctx).Err(); err != nil {
		t.Fatalf("host Redis connection closed: %v", err)
	}
	t.Logf("verified %d routing decisions across both servers", len(checks))
}

func sameJSON(got, want []byte) bool {
	if got == nil || want == nil {
		return got == nil && want == nil
	}
	var a, b any
	return json.Unmarshal(got, &a) == nil && json.Unmarshal(want, &b) == nil && reflect.DeepEqual(a, b)
}

func checkSubscription(t *testing.T, rdb *goredis.Client, channel string) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	b, err := darkredis.New(rdb, channel, &darkredis.Options{MaxMessageSizeBytes: 64})
	if err != nil {
		t.Fatal(err)
	}
	s := server.New(nil)
	defer s.Close()
	setup, done := context.WithCancel(ctx)
	if err := s.UseBackplane(setup, b); err != nil {
		done()
		t.Fatal(err)
	}
	done()
	if _, err := b.Subscribe(ctx, func(context.Context, []byte) error { return nil }); err == nil {
		t.Fatal("duplicate subscription")
	}
	if err := s.Publish(ctx, server.All(), "large", strings.Repeat("x", 65)); err == nil {
		t.Fatal("oversize publication reached Redis")
	}
	for _, bad := range []string{"{", strings.Repeat("x", 65)} {
		if err := rdb.Publish(ctx, channel, bad).Err(); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Publish(ctx, server.All(), "valid"); err != nil {
		t.Fatal(err)
	}
	for b.Stats().Received < 3 || b.Stats().DeliveryErrors < 1 {
		select {
		case <-ctx.Done():
			t.Fatalf("missing messages: %+v", b.Stats())
		case <-time.After(5 * time.Millisecond):
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if got := b.Stats(); got.Received != 3 || got.Published != 1 || got.DeliveryErrors != 1 || got.DroppedOversize != 1 || got.Rejected != 1 {
		t.Fatalf("limits: %+v", got)
	}
	if got := s.Stats(); got.InvalidBroadcasts != 1 || got.PublishErrors != 1 {
		t.Fatalf("server counters: %+v", got)
	}
	again := server.New(nil)
	defer again.Close()
	if err := again.UseBackplane(ctx, b); err != nil {
		t.Fatal(err)
	}
}

func checkSelfUnsubscribe(t *testing.T, rdb *goredis.Client, channel string) {
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	b, err := darkredis.New(rdb, channel, nil)
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan func() error, 1)
	result := make(chan error, 2)
	sub, err := b.Subscribe(ctx, func(context.Context, []byte) error {
		select {
		case closeSub := <-ready:
			result <- closeSub()
		default:
			result <- fmt.Errorf("previous listener called after close")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	ready <- sub.Close
	if err := b.Publish(ctx, []byte("first")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("subscription waited for its own listener")
	}
	next, err := b.Subscribe(ctx, func(_ context.Context, msg []byte) error {
		if string(msg) != "second" {
			result <- fmt.Errorf("unexpected payload %s", msg)
		} else {
			result <- nil
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := b.Publish(ctx, []byte("second")); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-result:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("new subscription did not receive publication")
	}
}
