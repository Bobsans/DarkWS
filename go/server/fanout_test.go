package server

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestAllRecipientsDuringChurn(t *testing.T) {
	host := NewLocal(nil, nil)
	s := host.Server()
	defer s.Close()
	open := func(count *atomic.Int64) *LocalConnection {
		c, err := host.Open(nil, nil, func(context.Context, []byte) error {
			count.Add(1)
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	publish := func() {
		// A connection can close after its snapshot was taken.
		if err := s.Publish(t.Context(), All(), "event"); err != nil && !errors.Is(err, context.Canceled) {
			t.Error(err)
		}
	}
	publish()
	var stable, old, current atomic.Int64
	open(&stable)
	first := open(&old)
	publish()
	first.Close()
	open(&current)
	publish()
	if old.Load() != 1 || current.Load() != 1 || stable.Load() != 2 {
		t.Fatal("snapshot did not follow replacement at the same connection count")
	}

	var wg sync.WaitGroup
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 50 {
				publish()
			}
		}()
	}
	for range 50 {
		open(new(atomic.Int64)).Close()
	}
	wg.Wait()
	if stable.Load() != 202 || current.Load() != 201 || old.Load() != 1 {
		t.Fatalf("deliveries during churn: stable=%d current=%d old=%d", stable.Load(), current.Load(), old.Load())
	}
}

func TestFanoutStopsDispatchButFinishesStartedWrites(t *testing.T) {
	for _, n := range []int{1, 96} {
		host := NewLocal(nil, nil)
		s := host.Server()
		ctx, cancel := context.WithCancel(t.Context())
		var started atomic.Int32
		release := make(chan struct{})
		limit := int32(min(n, 32))
		for range n {
			_, err := host.Open(nil, nil, func(send context.Context, _ []byte) error {
				if started.Add(1) == limit {
					cancel()
					close(release)
				}
				select {
				case <-release:
					return send.Err()
				case <-send.Done():
					return send.Err()
				}
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		err := s.Publish(ctx, All(), "event")
		cancel()
		s.Close()
		if !errors.Is(err, context.Canceled) || started.Load() != limit || s.Stats().Deliveries != uint64(limit) {
			t.Fatalf("n=%d: err=%v started=%d delivered=%d", n, err, started.Load(), s.Stats().Deliveries)
		}
	}
}

func TestFanoutIsolatesSlowRecipient(t *testing.T) {
	host := NewLocal(&Options{BroadcastSendTimeout: 100 * time.Millisecond}, nil)
	s := host.Server()
	defer s.Close()
	slow, err := host.Open(nil, nil, func(ctx context.Context, _ []byte) error {
		<-ctx.Done()
		if context.Cause(ctx) != context.DeadlineExceeded {
			t.Errorf("unexpected timeout cause: %v", context.Cause(ctx))
		}
		return ctx.Err()
	})
	if err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if _, err := host.Open(nil, nil, func(ctx context.Context, _ []byte) error {
			return ctx.Err()
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Publish(t.Context(), All(), "event"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("publish: %v", err)
	}
	if stats := s.Stats(); stats.Deliveries != 100 || stats.WriteErrors != 1 || slow.IsOpen() {
		t.Fatalf("incorrect delivery statistics: %+v", stats)
	}
}

func TestWriteBudgetReusedAcrossConnections(t *testing.T) {
	host := NewLocal(nil, nil)
	defer host.Server().Close()
	var budget writeBudget
	var previous context.Context
	for _, want := range []error{context.DeadlineExceeded, nil, context.Canceled, nil} {
		parent, disconnect := context.WithCancel(t.Context())
		c := &connection{server: host.Server(), ctx: parent, cancel: disconnect}
		timeout := time.Second
		if want == context.DeadlineExceeded {
			timeout = 10 * time.Millisecond
		}
		start := time.Now()
		c.sink = func(ctx context.Context, _ []byte) error {
			deadline, ok := ctx.Deadline()
			if !ok || deadline.Before(start.Add(timeout)) || ctx.Err() != nil {
				t.Fatalf("expected a fresh deadline, got %v, %v", deadline, ctx.Err())
			}
			if previous != nil && previous.Err() == nil {
				t.Fatal("previous write is still live")
			}
			previous = ctx
			if want == context.Canceled {
				disconnect()
			}
			if want != nil {
				<-ctx.Done()
			}
			return ctx.Err()
		}
		err := budget.write(c, nil, timeout)
		disconnect()
		if err != want || previous.Err() == nil || budget.active.Load() != nil {
			t.Fatalf("got %v, want %v and a released context", err, want)
		}
	}
}
