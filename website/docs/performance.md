---
sidebar_position: 7
title: Performance and quality
---

# Performance and quality

## Go and .NET comparison

The local run on 2026-12-18 used identical JSON inputs on Windows x64,
Ryzen 7 3700X, .NET 10.0.16 and Go 1.27.4. The table shows median milliseconds
per operation across three runs after the Go broadcast optimization.
Each run reports the median of five samples of 20 operations each.

| Operation | .NET | Go |
| --- | ---: | ---: |
| Broadcast to 100 local recipients | 0.0506 | 0.0682 |
| Broadcast to 1,000 local recipients | 0.3363 | 0.3227 |
| Broadcast to 10,000 local recipients | 3.2975 | 1.5855 |
| Parse 1,000 request envelopes | 4.5301 | 2.0144 |

These tests use counting sinks without network I/O. With a stable audience of
10,000 recipients, Go allocations dropped from 2.81 to 1.44 MB per broadcast.
.NET allocated 1.54 MB. A separate Go test with 100 loopback WebSockets
measured a drop from 0.837 to 0.708 ms per publication. Parsing leaves the
payload as a Go `json.RawMessage` or .NET `JsonElement`. See the
[methodology and CSV](https://github.com/Bobsans/DarkWS/blob/main/benchmarks/README.md#go-and-net-comparison).
The historical measurements below cover the .NET server only.

## Design choices that matter for throughput

- **One serialization per broadcast.** A broadcast is serialized once and the same
  bytes are written to every recipient.
- **Concurrent fanout.** Each recipient has an independent write timeout.
  Go runs up to 32 writes per broadcast in parallel and reuses worker timers.
- **Bounded work per connection.** A fixed number of concurrent requests and a
  bounded queue keep one busy client from exhausting the server, while heartbeats are
  answered immediately.
- **Serialized writes.** Each socket has one writer at a time; responses and
  broadcasts never interleave frames.
- **Redis delivery slots.** Up to 16 Redis deliveries run concurrently per instance.

## Benchmarks

Microbenchmarks from a local Release run of 5.0 on .NET 10.0.12, AMD Ryzen 7 3700X,
Windows 11 (median of five samples, 364-byte payload). The transport is an in-memory
sink that performs no network I/O, so these numbers show library overhead, not
end-to-end latency.

| Scenario | Recipients | Time per operation | Allocated per operation |
| --- | ---: | ---: | ---: |
| Serialize per recipient | 100 | 0.266 ms | 39.2 KB |
| Serialize once | 100 | 0.004 ms | 1.2 KB |
| In-memory fanout | 100 | 0.021 ms | 3.5 KB |
| Serialize per recipient | 1 000 | 2.901 ms | 385 KB |
| Serialize once | 1 000 | 0.009 ms | 1.2 KB |
| In-memory fanout | 1 000 | 0.143 ms | 11.8 KB |
| Serialize per recipient | 10 000 | 6.040 ms | 3.84 MB |
| Serialize once | 10 000 | 0.021 ms | 1.2 KB |
| In-memory fanout | 10 000 | 2.202 ms | 102 KB |
| Parse 1 000 requests | – | 4.438 ms | 984 KB |

- *Serialize per recipient* and *serialize once* compare naive per-client
  serialization with DarkWS's shared payload.
- *In-memory fanout* is a real `IBroadcaster.PublishAsync` through the in-memory
  backplane to every recipient: about 0.14 µs and 12 bytes per recipient at 1 000
  recipients.
- *Parse 1 000 requests* parses request envelopes, about 4 µs per request.

Run them yourself on an idle machine:

```bash
dotnet run --project benchmarks/DarkWS.Benchmarks -c Release
```

Results depend on hardware and runtime; compare runs on the same machine. They do not
model TLS, slow clients, or handler work.

## Tests

Check the [CI workflow](https://github.com/Bobsans/DarkWS/blob/main/.github/workflows/ci.yml) for the current test matrix. Exercise both directions when changing the protocol.

<CodeExample name="quality/tests" />

The CI workflow also performs these checks.

- Runs the browser client, compiled from source, on Node.js against a real DarkWS
  server.
- Tests the Redis backplane against StackExchange.Redis 2.13.17 and 3.5.15.
- Packs every NuGet package, checks its XML documentation and symbols, installs it
  into a clean consumer project, and runs it on all target frameworks.
- Packs the npm package from a clean copy to verify its build.
- Runs a Redis load regression that checks pending work and retained memory under a
  stuck recipient.

## API stability

Public .NET APIs are tracked with PublicApiAnalyzers: any change to the public surface must
be declared and reviewed, or the build fails. Breaking changes ship only in major
versions, with migration notes in the changelog and in [Upgrading](upgrading.md).
