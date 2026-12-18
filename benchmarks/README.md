# Manual performance measurements

Run on an idle machine with the SDK pinned by `global.json`:

```powershell
dotnet run --project benchmarks/DarkWS.Benchmarks -c Release
```

Use `-- --quick` for a small execution check. This project is built with the
solution, but its measurements do not run in PR tests or coverage gates.

Scenarios cover repeated versus shared broadcast serialization, actual in-memory
backplane fanout through `IBroadcaster` to 100/1000/10000 recipients, and parsing
1000 request envelopes per operation. The transport sink counts every delivery
and performs no network I/O. It does not model TLS, slow clients, or handler work.

CSV output reports the median across five samples (three in quick mode), with
two warm-up operations outside measurements. Allocations are process-wide so
fanout workers are included; unrelated runtime work can still add noise. Compare
Release runs on the same machine/runtime and keep their CSV output with the
review. These are microbenchmarks, not latency guarantees or CI pass thresholds.

The first local Release run is preserved in [results/2026-09-14.csv](results/2026-09-14.csv).
The 5.0.0 run published on the documentation site is [results/2026-09-29.csv](results/2026-09-29.csv).

## Go and .NET comparison

Run `pwsh ./benchmarks/compare.ps1` from the repository root with Go 1.24+
and the project .NET SDK. Use `-Quick` for smoke checks or `-NoRestore`
after a separate restore. Pipe the output to `Set-Content results.csv` to
save the combined CSV. Lines beginning with `#` contain run metadata.

The script runs the .NET Release benchmark and the optimized Go command
sequentially. It compares SHA-256 hashes of the request and broadcast JSON
and checks sample counts, iteration counts and scenario names before combining
results. The .NET process runs with tiered compilation disabled to avoid
changing JIT tiers during the matrix. The Windows Go timer uses
`QueryPerformanceCounter` to resolve short samples.

### Go broadcast optimization on 2026-12-18

The [comparison CSV](results/2026-12-18-fanout.csv) records a fresh baseline
and three full runs after changing Go. Each run used the same machine,
versions and inputs as the initial comparison below. Go before uses the
baseline. Go after and .NET use independent medians of the three follow-up
runs. Times cover one publication to the entire audience.

| Recipients | Go before, ms | Go after, ms | .NET, ms | Go before, bytes | Go after, bytes | .NET, bytes |
| ---: | ---: | ---: | ---: | ---: | ---: | ---: |
| 100 | 0.1232 | 0.0682 | 0.0506 | 33,365 | 16,029 | 17,764 |
| 1,000 | 1.0153 | 0.3227 | 0.3363 | 285,419 | 147,263 | 155,647 |
| 10,000 | 11.4005 | 1.5855 | 3.2975 | 2,807,497 | 1,442,744 | 1,542,088 |

With 1,000 recipients the time ranges overlap. At 10,000 recipients Go
took 1.36–2.05 ms and .NET took 2.72–3.70 ms. These measurements use a
stable audience. Go reuses the `All()` snapshot until membership changes,
distributes writes across up to 32 workers and reuses their timers. Each
write has an independent context. In a separate Go allocation profile for
1,000 synchronous recipients, allocations fell from 4,049 to 3,014 per call.

Run the Go benchmarks from `go/` to examine synchronous sinks, sinks that
watch cancellation, and a separate test with 100 loopback WebSockets.

```sh
go test ./server -run '^$' -bench '^BenchmarkFanout$' -benchmem
go test ./server -run '^$' -bench '^BenchmarkLoopbackFanout$' -benchmem -benchtime=1000x -count=3
```

In [nine loopback samples per version](results/2026-12-18-go-loopback.csv)
(three executions of the second command), median Go publish time dropped
from 0.837 to 0.708 ms. Process-wide allocations fell from 166,488 to
150,332 bytes and from 2,050 to 1,918 allocations per operation. This includes
client readers in the same process. Setup and the final delivery count check
are outside the timer. The benchmark measures server publication time and
does not wait for a client acknowledgement per message.

### Initial local run on 2026-12-18

Windows x64, Ryzen 7 3700X, .NET 10.0.16 with SDK 10.0.405, Go 1.27.4.
The installed SDK was used in a separate source copy because the pinned
10.0.401 was unavailable. Five samples of 20 operations after two warm-ups.
Times and allocations are independent medians. Inputs matched byte for byte.

| Operation | .NET ms | Go ms | .NET bytes | Go bytes |
| --- | ---: | ---: | ---: | ---: |
| In-memory broadcast to 100 | 0.0406 | 0.1291 | 17,764 | 32,968 |
| In-memory broadcast to 1,000 | 0.2572 | 1.1308 | 155,647 | 285,392 |
| In-memory broadcast to 10,000 | 2.5703 | 9.6360 | 1,542,088 | 2,807,836 |
| Parse 1,000 request envelopes | 3.6541 | 1.9751 | 984,027 | 384,495 |

The [complete CSV](results/2026-12-18-go-dotnet.csv) also includes shared
versus per-recipient serialization. Both broadcast paths use production
routing, deadlines and counting sinks, with every delivery checked. Go uses
bounded workers and .NET uses tasks. Parsing a 364-byte request produces
`json.RawMessage` in Go and `JsonElement` in .NET. Neither scenario binds an
application DTO. Runtime allocation accounting and scheduling differ.
These results describe a single machine, exclude Redis, TLS and network I/O,
and are independent of the historical 5.0 measurements.
