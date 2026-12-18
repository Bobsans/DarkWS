package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/coder/websocket"
)

// Exercise the actual delivery path with counting sinks, both for synchronous
// consumers and consumers that observe cancellation like a WebSocket writer.
func BenchmarkFanout(b *testing.B) {
	data := json.RawMessage(`{"Text":"` + strings.Repeat("x", 256) + `","Values":[0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15]}`)
	for _, watch := range []bool{false, true} {
		mode := "sync"
		if watch {
			mode = "watch"
		}
		for _, count := range []int{1, 100, 1000, 10000} {
			b.Run(fmt.Sprintf("%s/%d", mode, count), func(b *testing.B) {
				host := NewLocal(nil, nil)
				s := host.Server()
				defer s.Close()
				totals := make([]atomic.Int64, count)
				for i := range count {
					_, err := host.Open(nil, nil, func(ctx context.Context, data []byte) error {
						if watch {
							select {
							case <-ctx.Done():
								return ctx.Err()
							default:
							}
						}
						if len(data) == 0 {
							return ErrInvalidBroadcast
						}
						totals[i].Add(1)
						return ctx.Err()
					})
					if err != nil {
						b.Fatal(err)
					}
				}
				ctx := context.Background()
				b.ReportAllocs()
				for b.Loop() {
					if err := s.Publish(ctx, All(), "changed", data); err != nil {
						b.Fatal(err)
					}
				}
				for i := range totals {
					if totals[i].Load() != int64(b.N) {
						b.Fatalf("recipient %d got %d broadcasts, want %d", i, totals[i].Load(), b.N)
					}
				}
			})
		}
	}
}

// Include real loopback sockets and readers in this separate measurement.
// The final marker verifies every recipient outside the timed section.
func BenchmarkLoopbackFanout(b *testing.B) {
	const count = 100
	ctx, cancel := context.WithTimeout(b.Context(), 2*time.Minute)
	defer cancel()
	s := New(nil)
	ts := httptest.NewServer(s)
	defer ts.Close()
	defer s.Close()
	endpoint := "ws" + strings.TrimPrefix(ts.URL, "http")
	results := make(chan int, count)
	for range count {
		ws, _, err := websocket.Dial(ctx, endpoint, nil)
		if err != nil {
			b.Fatal(err)
		}
		defer ws.CloseNow()
		if err := ws.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
			b.Fatal(err)
		}
		if _, data, err := ws.Read(ctx); err != nil || string(data) != "pong" {
			b.Fatal("socket not ready", err)
		}
		go func() {
			n := 0
			for {
				_, msg, err := ws.Read(ctx)
				if err != nil {
					results <- -1
					return
				}
				if string(msg) == `{"id":"@","action":"end"}` {
					results <- n
					return
				}
				n++
			}
		}()
	}
	data := json.RawMessage(`{"Text":"` + strings.Repeat("x", 256) + `","Values":[0,1,2,3,4,5,6,7,8,9,10,11,12,13,14,15]}`)
	b.ReportAllocs()
	for b.Loop() {
		if err := s.Publish(ctx, All(), "changed", data); err != nil {
			b.Fatal(err)
		}
	}
	if err := s.Publish(ctx, All(), "end"); err != nil {
		b.Fatal(err)
	}
	for range count {
		if n := <-results; n != b.N {
			b.Fatalf("got %d broadcasts, want %d", n, b.N)
		}
	}
}
