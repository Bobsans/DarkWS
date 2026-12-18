---
sidebar_position: 5
title: Configuration and limits
---

# Configuration and limits

Set limits before accepting connections. This example restricts input to 256 KiB and allows eight concurrent requests per socket.

<CodeExample name="server/configuration" />

## Go defaults

`server.New` copies options. Zero values select a 1 MiB input limit, 16 concurrent requests, 5 s for admission, 2 min idle, 30 s for writes and 10 s for broadcast writes. Negative limits or timeouts panic during setup. Without an explicit list the browser origin must match the request host.

Use [`s.Shutdown(ctx)`](go.md#graceful-shutdown) to finish active requests.
`ShutdownTimeout` defaults to 10 seconds. Use `s.Close()` for an immediate stop.

## ASP.NET Core

Configure `DarkWsOptions` through `AddDarkWs`, `services.Configure<DarkWsOptions>`,
configuration binding, or `PostConfigure`; they run in the standard Options order.

Options are validated when first resolved and on host startup; invalid values throw
`OptionsValidationException`. Connections and singleton services capture the options
they use, so changing options at runtime does not reconfigure existing connections.

## Options

| Option | Default | Meaning |
| --- | --- | --- |
| `MaxMessageSizeBytes` | 1 MiB | Largest complete incoming message, all fragments included |
| `JsonOptions` | `JsonSerializerDefaults.Web` | Serialization of envelopes and payloads |
| `AllowNullPayloads` | `false` | Pass null to non-nullable reference parameters |
| `MaxConcurrentRequestsPerConnection` | 16 | Actions running at once on one connection |
| `RequestQueueTimeout` | 5 s | Wait for queue space before `BusyError` |
| `RunActionsOnThreadPool` | `false` | Start actions on the thread pool |
| `KeepAliveInterval` | 30 s | Transport keep-alive interval |
| `KeepAliveTimeout` | 30 s | Transport PONG deadline (.NET 9 and later) |
| `ReceiveIdleTimeout` | 2 min | Pending read deadline on all runtimes |
| `SendTimeout` | 30 s | Socket write deadline, after the send lock is acquired |
| `MaxConcurrentBroadcastSends` | 32 | Concurrent socket writes per local broadcast |
| `BroadcastSendTimeout` | 10 s | Per-recipient broadcast write deadline, after the send lock is acquired |
| `EnableCompression` | `false` | Negotiate permessage-deflate, each message compressed on its own |
| `ShutdownTimeout` | 10 s | Handlers, close hooks, and close handshake on shutdown |
| `AllowedOrigins` | empty (same host and port) | Browser origins allowed to open the endpoint |
| `AuthenticationQueryParameter` | `token` | Query parameter passed to the authenticator on upgrade |
| `AcceptAnonymousOnUpgradeAuthenticationException` | `false` | Accept anonymously when the upgrade authenticator throws |
| `KeepSessionOnFailedAuthentication` | `false` | Keep the session after a failed `auth:` |
| `InvalidActionError` | `darkws:error:invalid-action` | Code for unknown actions |
| `InvalidRequestError` | `darkws:error:invalid-request` | Code for malformed requests and payloads |
| `AuthorizationRequiredError` | `darkws:error:authorization-required` | Code for anonymous calls to protected actions |
| `RequestFailedError` | `darkws:error:request-failed` | Code for unexpected failures |
| `BusyError` | `darkws:error:busy` | Code for requests rejected by a full queue |

All timeouts must be positive and at most 4294967294 milliseconds.

## Message size

`MaxMessageSizeBytes` is checked before JSON parsing and covers all fragments of a
message, including authentication commands. A message exactly at the limit is
accepted. A larger one closes the connection with status **1009** (Message Too Big)
without dispatching the partial message. Raise the limit only if the application
really sends large messages; memory per connection grows with it.

## Request concurrency and backpressure

Each connection has its own queue:

- Up to `MaxConcurrentRequestsPerConnection` requests run at once (1 to
  `int.MaxValue - 4`).
- As many more ordinary requests wait in FIFO order.
- Four extra places are reserved for `auth:` and `logout`, which keep their order
  relative to requests.
- A separate intake holds at most `MaxConcurrentRequestsPerConnection + 4` messages
  while one admission worker waits for dispatcher space. It preserves request and
  command arrival order.
- Transport PONGs keep being read under load. Text `ping` replies use a separate
  worker with one pending ping slot; repeated pings are coalesced while a write is busy.

An ordinary request waiting for dispatcher space longer than `RequestQueueTimeout`
is answered with `darkws:error:busy`. Socket reads continue during that wait and
during reply writes. A full intake, or a command admitted to a full dispatcher
queue, closes the connection with status **1008** (Policy Violation).

Clients should limit in-flight work and pace batches by replies to avoid overflowing
the intake. `RequestQueueTimeout` need not be shorter than `KeepAliveTimeout`.
Budget for running requests, both bounded queues, one message being admitted, and
one being received, with each message up to `MaxMessageSizeBytes`, per connection.

DarkWS bounds work inside one connection only. Enforce the total number of
connections and per-user or per-IP limits in the host or reverse proxy.

## Liveness

Every server enforces `ReceiveIdleTimeout` (2 minutes) while waiting for input.
Each received data fragment resets it. Transport PONGs do not count as application
traffic. Keep the client's text heartbeat enabled, including on .NET 9 and 10.
Go and .NET 9+ also use transport PINGs and enforce `KeepAliveTimeout`.
Both keep-alive settings default to 30 seconds. .NET 8 lacks a transport PONG deadline.

## Sending and shutdown

The write timeout starts after the socket writer is acquired. A stalled write aborts
the connection. See [local broadcast errors](broadcasts.md) for partial delivery.

Resolve `DarkWsServer` from DI. Host shutdown starts draining automatically.
Call `await server.ShutdownAsync(token)` outside handlers for explicit shutdown.
For a single socket call `await server.CloseConnectionAsync(id, token)`.
Go equivalents are `s.Shutdown(ctx)` and `s.CloseConnection(ctx, id)`.
Both stop dispatching queued work, allow running actions to reply, then close sockets.
Calling from the socket's own action initiates its close without waiting for itself.
Peer disconnect cancels outstanding work. The default shutdown budget is 10 seconds.
For immediate cancellation call `server.Close()` or `s.Close()`.
Honor cancellation and copy HTTP data needed after the upgrade request ends.

`server.Stats()` and `s.Stats()` report active connections and requests, cumulative
outcomes and duration, queue pressure, authentication failures, broadcasts, local
deliveries, write errors and shutdown timeouts. Reading a snapshot preserves totals.

## JSON

`JsonOptions` is shared by all handlers. It uses web defaults: camelCase application
DTO property names and case-insensitive reading. The envelope names `id`, `action`,
`data`, and `error` are fixed by `JsonPropertyName` attributes and do not change with
the naming policy. Clients must match the DTO schema inside `data`. The
[Redis envelope](../redis-protocol.md#wire-format) uses independent serializer settings.

## Logging

- Successful actions and malformed client requests are logged at `Debug`.
- Unexpected handler failures and exceptions thrown by the authenticator, on upgrade
  or on `auth:`, are errors. A rejected token (a null session) is not logged.
- Handler exception messages are logged, never sent to clients.
