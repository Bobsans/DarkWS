// Package redis connects DarkWS servers via literal Redis Pub/Sub channels.
// The application owns the go-redis client. Each server owns its subscription.
package redis

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Bobsans/DarkWS/go/v5/internal/diagnostics"
	goredis "github.com/redis/go-redis/v9"
)

// Options controls the independent Redis envelope size and per-node queue.
type Options struct {
	// Logger receives operational events. Nil disables logging.
	Logger              *slog.Logger
	QueueCapacity       int // Default 256. Drop the newest publication when full.
	MaxMessageSizeBytes int // Default 1 MiB, including routing fields.
}

// Backplane implements server.Backplane. Use one instance per DarkWS server.
type Backplane struct {
	client                                         goredis.UniversalClient
	channel                                        string
	opts                                           Options
	active                                         atomic.Bool
	received, oversize, overflow, rejected, failed atomic.Uint64
	published, publishErrors                       atomic.Uint64
}

// New configures a literal channel. Call Server.UseBackplane before serving requests.
func New(client goredis.UniversalClient, channel string, options *Options) (*Backplane, error) {
	if client == nil || strings.TrimSpace(channel) == "" {
		return nil, errors.New("darkws: Redis client and channel required")
	}
	var opts Options
	if options != nil {
		opts = *options
	}
	if opts.QueueCapacity < 0 || opts.MaxMessageSizeBytes < 0 {
		return nil, errors.New("darkws: negative Redis limit")
	}
	if opts.QueueCapacity == 0 {
		opts.QueueCapacity = 256
	}
	if opts.MaxMessageSizeBytes == 0 {
		opts.MaxMessageSizeBytes = 1 << 20
	}
	return &Backplane{client: client, channel: channel, opts: opts}, nil
}

// Stats reports cumulative counters for this backplane.
type Stats struct {
	Received, DroppedOversize, DroppedCapacity, Rejected, DeliveryErrors uint64
	Published, PublishErrors                                             uint64
}

// Stats returns the counters without resetting them.
func (b *Backplane) Stats() Stats {
	return Stats{
		Received: b.received.Load(), DroppedOversize: b.oversize.Load(), DroppedCapacity: b.overflow.Load(),
		Rejected: b.rejected.Load(), DeliveryErrors: b.failed.Load(),
		Published: b.published.Load(), PublishErrors: b.publishErrors.Load(),
	}
}

// Metric is a cumulative Redis counter with the same labels as DarkWS.Redis.
type Metric struct {
	Name    string
	Channel string
	Reason  string
	Value   uint64
}

// Metrics returns a fresh snapshot for a metrics exporter. An empty Reason
// means that only the channel label applies.
func (b *Backplane) Metrics() []Metric {
	stats := b.Stats()
	return []Metric{
		{"darkws.redis.received", b.channel, "", stats.Received},
		{"darkws.redis.dropped", b.channel, "oversize", stats.DroppedOversize},
		{"darkws.redis.dropped", b.channel, "capacity", stats.DroppedCapacity},
		{"darkws.redis.rejected", b.channel, "", stats.Rejected},
		{"darkws.redis.published", b.channel, "", stats.Published},
		{"darkws.redis.publish_errors", b.channel, "", stats.PublishErrors},
		{"darkws.redis.delivery_errors", b.channel, "", stats.DeliveryErrors},
	}
}

// Publish completes when Redis accepts the envelope. No local echo is added.
func (b *Backplane) Publish(ctx context.Context, wire []byte) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if len(wire) > b.opts.MaxMessageSizeBytes {
		b.rejected.Add(1)
		b.log(slog.LevelWarn, "darkws.redis.rejected")
		return fmt.Errorf("darkws: Redis envelope exceeds %d bytes", b.opts.MaxMessageSizeBytes)
	}
	err := b.client.Publish(ctx, b.channel, wire).Err()
	if err != nil {
		b.publishErrors.Add(1)
		b.log(slog.LevelWarn, "darkws.redis.publish_failed")
	} else {
		b.published.Add(1)
	}
	return err
}

func (b *Backplane) log(level slog.Level, event string) {
	diagnostics.Log(b.opts.Logger, level, event)
}

// Subscribe waits for the SUBSCRIBE acknowledgement. The context limits setup.
// Closing the returned handle cancels delivery and releases the subscription.
// In-flight listeners receive cancellation and may finish after Close returns.
func (b *Backplane) Subscribe(ctx context.Context, deliver func(context.Context, []byte) error) (io.Closer, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if deliver == nil {
		return nil, errors.New("darkws: missing Redis listener")
	}
	if !b.active.CompareAndSwap(false, true) {
		return nil, errors.New("darkws: Redis subscription already active")
	}
	ps := b.client.Subscribe(ctx)
	// Explicitly observe both the command error and the server's acknowledgement.
	stop := context.AfterFunc(ctx, func() { ps.Close() })
	err := ps.Subscribe(ctx, b.channel)
	if err == nil {
		var ack any
		ack, err = ps.ReceiveTimeout(ctx, 10*time.Second)
		if err == nil {
			sub, ok := ack.(*goredis.Subscription)
			if !ok || sub.Kind != "subscribe" || sub.Channel != b.channel {
				err = errors.New("darkws: unexpected Redis subscribe reply")
			}
		}
	}
	if !stop() || ctx.Err() != nil {
		err = ctx.Err()
	}
	if err != nil {
		ps.Close()
		b.active.Store(false)
		b.log(slog.LevelWarn, "darkws.redis.subscribe_failed")
		return nil, err
	}

	lifetime, cancel := context.WithCancel(context.Background())
	sub := &subscription{owner: b, ps: ps, cancel: cancel, stopped: make(chan struct{})}
	queue := make(chan string, b.opts.QueueCapacity)
	// Use go-redis's health checks and automatic resubscription, but keep the
	// buffered payloads in our own bounded queue after checking the size.
	incoming := ps.Channel(goredis.WithChannelSize(0))
	go func() {
		defer close(sub.stopped)
		defer close(queue)
		for msg := range incoming {
			if lifetime.Err() == nil && msg.Channel == b.channel {
				b.enqueue(queue, msg.Payload)
			}
		}
	}()
	for range 16 {
		go func() {
			for raw := range queue {
				if lifetime.Err() != nil {
					return
				}
				b.deliver(lifetime, deliver, []byte(raw))
			}
		}()
	}
	b.log(slog.LevelDebug, "darkws.redis.subscribed")
	return sub, nil
}

// Isolate application listener failures to one delivery. Never include a
// payload, a panic value or an error from a driver in the log.
func (b *Backplane) deliver(ctx context.Context, fn func(context.Context, []byte) error, wire []byte) {
	var err error
	defer func() {
		if (recover() != nil || err != nil) && ctx.Err() == nil {
			b.failed.Add(1)
			b.log(slog.LevelWarn, "darkws.redis.delivery_failed")
		}
	}()
	err = fn(ctx, wire)
}

func (b *Backplane) enqueue(queue chan<- string, payload string) {
	b.received.Add(1)
	if len(payload) > b.opts.MaxMessageSizeBytes {
		b.oversize.Add(1)
		return
	}
	select {
	case queue <- payload:
	default:
		b.overflow.Add(1)
	}
}

type subscription struct {
	owner   *Backplane
	ps      *goredis.PubSub
	cancel  context.CancelFunc
	stopped chan struct{}
	once    sync.Once
	err     error
}

func (s *subscription) Close() error {
	s.once.Do(func() {
		s.cancel()
		s.err = s.ps.Close()
		// A listener may close its own subscription. Only join the intake
		// goroutine here. Workers exit on cancellation or queue closure.
		<-s.stopped
		s.owner.active.Store(false)
		s.owner.log(slog.LevelDebug, "darkws.redis.unsubscribed")
	})
	return s.err
}
