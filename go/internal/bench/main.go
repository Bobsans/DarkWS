// Command bench mirrors benchmarks/DarkWS.Benchmarks/Program.cs.
package main

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"flag"
	"fmt"
	"runtime"
	"slices"
	"strings"
	"sync/atomic"

	"github.com/Bobsans/DarkWS/go/v5/server"
)

type envelope struct {
	ID     string          `json:"id"`
	Action string          `json:"action"`
	Data   json.RawMessage `json:"data"`
}

var consumed int

func marshal(v any) []byte {
	data, err := json.Marshal(v)
	if err != nil {
		panic(err)
	}
	return data
}

func main() {
	quick := flag.Bool("quick", false, "smoke run")
	flag.Parse()
	counts := []int{100, 1000, 10000}
	samples, iterations := 5, 20
	if *quick {
		samples, iterations = 3, 1
		counts = counts[:1]
	}
	// Match the pre-serialized .NET JsonElement, including PascalCase keys.
	values := make([]int, 16)
	for i := range values {
		values[i] = i
	}
	payload := json.RawMessage(marshal(struct {
		Text   string
		Values []int
	}{strings.Repeat("x", 256), values}))
	msg := envelope{"@", "changed", payload}
	input := marshal(envelope{"request", "example:echo", payload})
	fmt.Printf("# %s; samples=%d; iterations=%d; payload_bytes=%d; request_sha256=%X; broadcast_sha256=%X\n",
		runtime.Version(), samples, iterations, len(input), sha256.Sum256(input), sha256.Sum256(marshal(msg)))
	fmt.Println("scenario,recipients,median_ms_per_operation,median_allocated_bytes_per_operation")

	measure := func(name string, count int, op func()) {
		op()
		op()
		elapsed := make([]float64, samples)
		allocated := make([]float64, samples)
		for sample := range samples {
			runtime.GC()
			var before, after runtime.MemStats
			runtime.ReadMemStats(&before)
			start := ticks()
			for range iterations {
				op()
			}
			elapsed[sample] = float64(ticks()-start) * 1000 / float64(ticksPerSecond) / float64(iterations)
			runtime.ReadMemStats(&after)
			allocated[sample] = float64(after.TotalAlloc-before.TotalAlloc) / float64(iterations)
		}
		slices.Sort(elapsed)
		slices.Sort(allocated)
		fmt.Printf("%s,%d,%.4f,%.0f\n", name, count, elapsed[samples/2], allocated[samples/2])
	}
	for _, count := range counts {
		measure("serialize-per-recipient", count, func() {
			for range count {
				consumed += len(marshal(msg))
			}
		})
		measure("serialize-once", count, func() {
			data := marshal(msg)
			for range count {
				consumed += len(data)
			}
		})

		h := server.NewLocal(nil, nil)
		counters := make([]atomic.Int64, count)
		for i := range count {
			_, err := h.Open(nil, nil, func(ctx context.Context, data []byte) error {
				if err := ctx.Err(); err != nil {
					return err
				}
				if len(data) == 0 {
					panic("empty broadcast")
				}
				counters[i].Add(1)
				return nil
			})
			if err != nil {
				panic(err)
			}
		}
		measure("in-memory-fanout", count, func() {
			if err := h.Server().Publish(context.Background(), server.All(), "changed", payload); err != nil {
				panic(err)
			}
		})
		for i := range counters {
			if counters[i].Load() != int64(2+samples*iterations) {
				panic("incomplete fanout")
			}
		}
		if err := h.Server().Shutdown(context.Background()); err != nil {
			panic(err)
		}
	}
	measure("parse-1000-requests", 1, func() {
		for range 1000 {
			var request envelope
			if err := json.Unmarshal(input, &request); err != nil {
				panic(err)
			}
			consumed += len(request.ID) + len(request.Action)
		}
	})
	runtime.KeepAlive(consumed)
}
