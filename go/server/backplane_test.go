package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"reflect"
	"testing"
)

func TestRedisProtocolVectors(t *testing.T) {
	raw, err := os.ReadFile("../../protocol/test-vectors/redis.json")
	if errors.Is(err, os.ErrNotExist) {
		t.Skip("fixtures only ship in the full repository")
	}
	if err != nil {
		t.Fatal(err)
	}
	var fixture struct {
		Version           string
		Messages, Invalid []json.RawMessage
	}
	if err := json.Unmarshal(raw, &fixture); err != nil || fixture.Version != "1.0" || len(fixture.Messages) < 5 || len(fixture.Invalid) == 0 {
		t.Fatalf("invalid Redis fixtures: %v", err)
	}
	for i, wire := range fixture.Messages {
		var message BroadcastMessage
		if err := json.Unmarshal(wire, &message); err != nil {
			t.Fatalf("decode %s: %v", wire, err)
		}
		if i < 5 && message.Target.Type() != BroadcastTargetType(i) {
			t.Fatalf("selector %d: %+v", i, message.Target)
		}
		encoded, err := json.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		var a, b any
		if json.Unmarshal(wire, &a) != nil || json.Unmarshal(encoded, &b) != nil || !reflect.DeepEqual(a, b) {
			t.Fatalf("changed envelope: %s -> %s", wire, encoded)
		}
	}
	for _, wire := range fixture.Invalid {
		var msg BroadcastMessage
		if err := json.Unmarshal(wire, &msg); !errors.Is(err, ErrInvalidBroadcast) {
			t.Fatalf("accepted %s", wire)
		}
	}
}

func TestRejectInvalidRouting(t *testing.T) {
	for _, wire := range []string{
		"not JSON",
		`{"action":"a","targetId":null}`,
		`{"target":null,"action":"a","targetId":null}`,
		`{"target":0,"targetId":"c","action":"a"}`,
		`{"target":99,"targetId":null,"action":"a"}`,
		`{"target":2,"target":0,"targetId":null,"action":"a"}`,
		`{"target":4,"targetId":null,"action":"a","groups":["a"],"Except":{"sessionId":"s"}}`,
		`{"target":4,"targetId":null,"action":"a","groups":["a"],"except":{"sessionId":"s","sessionId":"other"}}`,
		`{"target":1,"targetId":" ","action":"a"}`,
		`{"target":2,"action":"a"}`,
		`{"target":0,"targetId":null,"action":"a","groups":[]}`,
		`{"target":4,"targetId":null,"action":"a","groups":["a"],"except":{"sessionId":" "}}`,
		`{"target":4,"targetId":null,"action":"a","groups":["a"],"except":{"unrecognized":"s"}}`,
		`{"target":4,"targetId":null,"action":"a","groups":["a"],"except":false}`,
	} {
		var msg BroadcastMessage
		if err := json.Unmarshal([]byte(wire), &msg); err == nil {
			t.Fatalf("accepted %s", wire)
		}
	}
}

type loopback struct {
	deliver func(context.Context, []byte) error
	sent    int
	closed  bool
	failure error
}

func (b *loopback) Subscribe(_ context.Context, deliver func(context.Context, []byte) error) (io.Closer, error) {
	if b.failure != nil {
		return nil, b.failure
	}
	b.deliver = deliver
	return b, nil
}
func (b *loopback) Close() error { b.closed = true; return nil }
func (b *loopback) Publish(ctx context.Context, data []byte) error {
	b.sent++
	if b.sent > 1 {
		return errors.New("publication loop")
	}
	return b.deliver(ctx, data)
}

func TestBackplaneLifecycle(t *testing.T) {
	s := New(nil)
	ctx := t.Context()
	b := &loopback{failure: errors.New("setup failed")}
	if !errors.Is(s.UseBackplane(ctx, b), b.failure) {
		t.Fatal("did not report setup error")
	}
	b.failure = nil
	if err := s.UseBackplane(ctx, b); err != nil {
		t.Fatal(err)
	}
	if err := s.UseBackplane(ctx, b); err == nil {
		t.Fatal("accepted duplicate subscription")
	}
	if err := s.Publish(ctx, ToGroups(), "ignored"); err != nil {
		t.Fatal(err)
	}
	if err := s.Publish(ctx, ToConnection("remote"), "test", nil); err != nil || b.sent != 1 {
		t.Fatalf("delivery count %d: %v", b.sent, err)
	}
	if err := s.Close(); err != nil || !b.closed {
		t.Fatal("subscription leaked")
	}
	if !errors.Is(s.UseBackplane(ctx, b), http.ErrServerClosed) {
		t.Fatal("attached after close")
	}
}

func TestMessageAdapterRejectsInvalidInputBeforeDelivery(t *testing.T) {
	raw := new(loopback)
	adapter := AsMessageBackplane(raw)
	var received []BroadcastMessage
	sub, err := adapter.Subscribe(t.Context(), func(_ context.Context, msg BroadcastMessage) error {
		received = append(received, msg)
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sub.Close()
	if err := adapter.Publish(t.Context(), BroadcastMessage{Action: "invalid"}); !errors.Is(err, ErrInvalidBroadcast) || raw.sent != 0 {
		t.Fatal("published invalid target")
	}
	if err := raw.deliver(t.Context(), []byte(`{"target":0,"targetId":null,"action":"broken"}{}`)); !errors.Is(err, ErrInvalidBroadcast) {
		t.Fatal(err)
	}
	if err := adapter.Publish(t.Context(), BroadcastMessage{Target: ToSession("a"), Action: "ok"}); err != nil {
		t.Fatal(err)
	}
	if len(received) != 1 || received[0].Target.ID() != "a" || received[0].Data != nil {
		t.Fatalf("unexpected delivery: %+v", received)
	}
}
