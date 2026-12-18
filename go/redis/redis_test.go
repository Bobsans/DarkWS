package redis

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"

	goredis "github.com/redis/go-redis/v9"
)

func TestLimitsAndCancellation(t *testing.T) {
	rdb := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:0"})
	defer rdb.Close()
	if _, err := New(nil, "test", nil); err == nil {
		t.Fatal("missing client")
	}
	if _, err := New(rdb, " ", nil); err == nil {
		t.Fatal("blank channel")
	}
	if _, err := New(rdb, "test", &Options{QueueCapacity: -1}); err == nil {
		t.Fatal("negative capacity")
	}
	b, err := New(rdb, "test", &Options{MaxMessageSizeBytes: 3, QueueCapacity: 1})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if !errors.Is(b.Publish(ctx, nil), context.Canceled) {
		t.Fatal("published after cancellation")
	}
	if _, err := b.Subscribe(ctx, nil); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if _, err := b.Subscribe(t.Context(), nil); err == nil {
		t.Fatal("nil listener")
	}
	if err := b.Publish(t.Context(), []byte("four")); err == nil {
		t.Fatal("oversized publication accepted")
	}
	q := make(chan string, b.opts.QueueCapacity)
	b.enqueue(q, "one")
	b.enqueue(q, "two")
	b.enqueue(q, "four")
	if len(q) != 1 || <-q != "one" {
		t.Fatal("oldest message must stay queued")
	}
	want := Stats{Received: 3, DroppedOversize: 1, DroppedCapacity: 1, Rejected: 1}
	if b.Stats() != want {
		t.Fatalf("stats: %+v", b.Stats())
	}
	metrics := b.Metrics()
	wantMetrics := map[string]uint64{
		"darkws.redis.received": 3, "darkws.redis.dropped/oversize": 1,
		"darkws.redis.dropped/capacity": 1, "darkws.redis.rejected": 1,
	}
	for _, metric := range metrics {
		if metric.Channel != "test" {
			t.Fatal("missing channel")
		}
		key := metric.Name
		if metric.Reason != "" {
			key += "/" + metric.Reason
		}
		if metric.Value != wantMetrics[key] {
			t.Errorf("metric %s: %d", key, metric.Value)
		}
		delete(wantMetrics, key)
	}
	if len(wantMetrics) != 0 {
		t.Fatal("incomplete metrics", wantMetrics)
	}
}

func TestListenerFailuresAreIsolatedAndRedacted(t *testing.T) {
	rdb := goredis.NewClient(&goredis.Options{Addr: "127.0.0.1:0"})
	defer rdb.Close()
	var logs bytes.Buffer
	b, err := New(rdb, "marker-channel", &Options{Logger: slog.New(slog.NewTextHandler(&logs, nil)), MaxMessageSizeBytes: 8})
	if err != nil {
		t.Fatal(err)
	}
	ctx := t.Context()
	b.deliver(ctx, func(context.Context, []byte) error { panic("marker-panic") }, []byte("marker-wire"))
	b.deliver(ctx, func(context.Context, []byte) error { return errors.New("marker-error") }, nil)
	called := false
	b.deliver(ctx, func(context.Context, []byte) error { called = true; return nil }, nil)
	if !called || b.Stats().DeliveryErrors != 2 {
		t.Fatal(b.Stats())
	}
	if err := b.Publish(ctx, []byte("marker-message")); err == nil {
		t.Fatal("oversize publication accepted")
	}
	if strings.Contains(logs.String(), "marker-") || !strings.Contains(logs.String(), "darkws.redis.delivery_failed") || !strings.Contains(logs.String(), "darkws.redis.rejected") {
		t.Fatal("unexpected Redis logs")
	}
}
