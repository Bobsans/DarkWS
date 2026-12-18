package server_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"sync"
	"testing"

	"github.com/Bobsans/DarkWS/go/v5/server"
	"github.com/coder/websocket"
)

func identify(t *testing.T, ws *websocket.Conn) string {
	t.Helper()
	send(t, ws, `{"id":"id","action":"id"}`)
	var reply struct{ Data string }
	if err := json.Unmarshal([]byte(receive(t, ws)), &reply); err != nil || reply.Data == "" {
		t.Fatal("missing connection ID")
	}
	return reply.Data
}

func registryServer() *server.Server {
	s := server.New(&server.Options{Authenticate: authenticate})
	server.Handle(s, "id", func(ctx context.Context, _ server.NoData) (string, error) { return server.ConnectionID(ctx), nil }, server.AllowAnonymous)
	return s
}

func TestRegistrySnapshotsRefreshAndReauthentication(t *testing.T) {
	s := registryServer()
	registry := s.Connections()
	closed := make(chan bool, 3)
	s.AddConnectionHooks(server.ConnectionHooks{OnClose: func(ctx context.Context) error {
		info, ok := server.ConnectionFromContext(ctx)
		_, present := registry.Find(info.ID)
		closed <- ok && !present && !registry.Refresh(info)
		return nil
	}})
	endpoint := serve(t, s)
	first := dial(t, endpoint+"?token=alice")
	second := dial(t, endpoint+"?token=alice")
	guest := dial(t, endpoint)
	id := identify(t, first)
	other := identify(t, second)
	anonymous, _ := registry.Find(identify(t, guest))
	if len(registry.GetAll()) != 3 || len(registry.GetBySession("alice")) != 2 || len(registry.GetByGroup("room")) != 2 || anonymous.Session != nil || registry.Refresh(anonymous) {
		t.Fatal("unexpected initial membership")
	}
	if _, ok := server.ConnectionFromContext(t.Context()); ok {
		t.Fatal("exposed connection outside request")
	}
	stale, ok := registry.Find(id)
	if !ok {
		t.Fatal("lookup failed")
	}
	change, _ := registry.Find(id)
	change.Session.ID = "bob"
	if registry.Refresh(change) {
		t.Fatal("session ID changed by refresh")
	}
	change.Session.ID = "alice"
	change.Session.Groups = []string{" "}
	if registry.Refresh(change) {
		t.Fatal("invalid group accepted")
	}
	change.Session.Groups = []string{"green", "green"}
	change.Session.Value = "untrusted"
	if !registry.Refresh(change) {
		t.Fatal("refresh failed")
	}
	change.Session.Groups[0] = "mutated"
	current, _ := registry.Find(id)
	if current.Session.Value != nil || !slices.Equal(current.Session.Groups, []string{"green"}) || registry.Refresh(stale) {
		t.Fatal("unsafe or stale snapshot")
	}
	room := registry.GetByGroup("room")
	if len(room) != 1 || room[0].ID != other || len(registry.GetByGroup("green")) != 1 {
		t.Fatal("wrong recipients")
	}
	if err := s.Publish(t.Context(), server.ToGroups("green", "room", "green").ExceptConnection(other), "changed"); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(t.Context(), server.All(), "marker"); err != nil {
		t.Fatal(err)
	}
	expect(t, first, `{"id":"@","action":"changed"}`)
	for _, ws := range []*websocket.Conn{first, second, guest} {
		expect(t, ws, `{"id":"@","action":"marker"}`)
	}
	send(t, first, "auth:alice")
	expect(t, first, "auth:success")
	if registry.Refresh(current) || len(registry.GetByGroup("green")) != 0 {
		t.Fatal("stale revision survived same-ID reauthentication")
	}
	send(t, first, "auth:bob")
	expect(t, first, "auth:success")
	if len(registry.GetBySession("bob")) != 1 || len(registry.GetBySession("alice")) != 1 {
		t.Fatal("old session index remains")
	}
	send(t, second, "logout")
	expect(t, second, "logout:success")
	if len(registry.GetBySession("alice")) != 0 || len(registry.GetByGroup("team")) != 1 {
		t.Fatal("logout left index entries")
	}
	s.Disconnect(id)
	if !waitFor(t, closed) || len(registry.GetBySession("bob")) != 0 || len(registry.GetByGroup("team")) != 0 {
		t.Fatal("disconnect retained membership")
	}
}

func TestRefreshDoesNotChangeAdmittedAction(t *testing.T) {
	s := registryServer()
	snapshots := make(chan server.Connection, 1)
	release := make(chan struct{})
	server.Handle(s, "captured", func(ctx context.Context, _ server.NoData) (string, error) {
		info, _ := server.ConnectionFromContext(ctx)
		snapshots <- info
		select {
		case <-release:
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if s.Connections().Refresh(info) {
			return "stale", nil
		}
		return server.SessionFromContext(ctx).Groups[0], nil
	})
	server.Handle(s, "live", func(ctx context.Context, _ server.NoData) (string, error) {
		return server.SessionFromContext(ctx).Groups[0], nil
	})
	ws := dial(t, serve(t, s)+"?token=alice")
	send(t, ws, `{"id":"old","action":"captured"}`)
	snapshot := waitFor(t, snapshots)
	// Modify a fresh copy. The pending action still owns the original snapshot.
	fresh, _ := s.Connections().Find(snapshot.ID)
	fresh.Session.Groups = []string{"new"}
	if !s.Connections().Refresh(fresh) {
		t.Fatal("refresh failed")
	}
	send(t, ws, `{"id":"next","action":"live"}`)
	expect(t, ws, `{"id":"next","data":"new"}`)
	close(release)
	expect(t, ws, `{"id":"old","data":"team"}`)
}

func TestConcurrentRefreshHasOneWinner(t *testing.T) {
	s := registryServer()
	ws := dial(t, serve(t, s)+"?token=alice")
	id := identify(t, ws)
	registry := s.Connections()
	const writers = 16
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make(chan string, writers)
	for i := range writers {
		update, _ := registry.Find(id)
		group := fmt.Sprintf("g-%d", i)
		update.Session.Groups = []string{group}
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			if registry.Refresh(update) {
				results <- group
			}
			registry.GetBySession("alice")
			registry.GetByGroup(group)
			registry.GetAll()
		}()
	}
	close(start)
	wg.Wait()
	if len(results) != 1 {
		t.Fatalf("%d successful updates", len(results))
	}
	winner := <-results
	found := registry.GetByGroup(winner)
	if len(found) != 1 || found[0].ID != id || len(registry.GetByGroup("team")) != 0 {
		t.Fatal("inconsistent membership")
	}
}

func TestUnionRemainsConsistentDuringRefresh(t *testing.T) {
	s := registryServer()
	ws := dial(t, serve(t, s)+"?token=alice")
	id := identify(t, ws)
	registry := s.Connections()
	done := make(chan error, 1)
	go func() {
		for i := range 400 {
			updated, ok := registry.Find(id)
			if !ok {
				done <- fmt.Errorf("socket disappeared")
				return
			}
			updated.Session.Groups = [][]string{{"team"}, {"room"}, {"team", "room"}}[i%3]
			if !registry.Refresh(updated) {
				done <- fmt.Errorf("refresh failed on iteration %d", i)
				return
			}
		}
		done <- nil
	}()
	for i := range 60 {
		if err := s.Publish(t.Context(), server.ToGroups("team", "room"), "update", i); err != nil {
			t.Fatal(err)
		}
		expect(t, ws, fmt.Sprintf(`{"id":"@","action":"update","data":%d}`, i))
	}
	if err := waitFor(t, done); err != nil {
		t.Fatal(err)
	}
}
