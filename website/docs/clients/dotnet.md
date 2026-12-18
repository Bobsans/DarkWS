---
title: .NET client
---

# .NET client

`DarkWS.Client` is an async client for .NET 8, 9, and 10. It has no runtime package
dependencies and no ASP.NET requirement, so it works in console apps, services,
desktop apps, and integration tests.

See [Connection](connection.md), [Requests](requests.md), [Subscriptions](subscriptions.md), [Authentication](authentication.md), [Reconnection](reconnection.md) and [Timeouts](timeouts.md) for shared examples.

<CodeExample name="install/client" />

<CodeExample name="start/client" />

## Options

| Option | Default | Meaning |
| --- | --- | --- |
| `Endpoint` | required | `ws://` or `wss://` URI |
| `Query` | none | Function returning additional URL parameters for each attempt, encoded and appended to the endpoint |
| `RequestOptions` | none | Per-action defaults for reply timeout, retries and jitter |
| `ControlTimeout` | 30 s | Authentication and logout replies, including restoration. Set `null` to inherit `RequestTimeout` |
| `ReconnectTimeout` | 1 s | Base delay for reconnect backoff |
| `ConnectionTimeout` | 30 s | Opening the socket |
| `SendTimeout` | 30 s | Writing a message |
| `RequestTimeout` | 60 s | Waiting for a reply; `Timeout.InfiniteTimeSpan` disables it |
| `CloseTimeout` | 5 s | Graceful close in `DisposeAsync` |
| `Reconnect` | `true` | Reconnect after transport failures |
| `PingInterval` / `PongTimeout` | 30 s each | Idle time before a ping / deadline for its pong |
| `MaxMessageSizeBytes` | 1 MiB | Largest incoming message, all fragments included |
| `MaxPendingRequests` | 256 | Pending calls, including authentication and connection waits |
| `NotificationQueueCapacity` | 256 | Waiting messages per subscription |
| `DisableHeartbeat` | `false` | Disable ping and pong deadlines |
| `RequirePong` | `true` | Set false to accept any incoming message |
| `StrictProtocol` | `true` | Reject malformed text envelopes |
| `AllowAnonymous` | `false` | Allow anonymous use after a failed automatic login |
| `OnMessage`, `OnSend` | none | Observe broadcasts and outgoing action/ID metadata |
| `Logger` | none | Receive diagnostic event names and categories. Read `Stats()` for counters |
| `JsonOptions` | `JsonSerializerDefaults.Web` | Private copy of serialization options |
| `ConfigureWebSocketOptionsAsync` | none | Configure each upgrade request |
| `AuthenticationTokenProvider` | none | Token for automatic authentication |

Finite timeouts must be 1 to 4294967294 milliseconds. Connection, send, and reply
waits are separate, so a call can take their sum; use a cancellation token for an
overall deadline. Server backpressure can delay `pong`, so tune the heartbeat for
your workload.

Each successful message write and each received data fragment restarts `PingInterval`,
including authentication traffic and `pong`. Pings resume after a full idle interval.
Once a ping is sent, only `pong` completes its wait; other traffic does not extend
`PongTimeout`. A new connection starts a fresh idle interval.

The client closes the socket with status 1003 if the server sends a binary frame.

## Dependency injection

`DarkWS.Client.DependencyInjection` registers the client in Microsoft DI. It
references only DI abstractions, not ASP.NET or the Generic Host.

<CodeExample name="dotnet/install-di" />

<CodeExample name="dotnet/register" />

`AddDarkWsClient` registers one lazy singleton `IDarkWsClient`. Resolving it does not
connect; the first request or `ConnectAsync` does. The container owns disposal:
consumers dispose their subscriptions, not the client. Duplicate or conflicting
registrations throw before changing the collection.

Configure from other services:

<CodeExample name="dotnet/configure" />

`TokenStore` must be safe to use from a singleton. Do not capture scoped services in
singleton callbacks.

### One session per scope

A singleton suits one shared server identity. For a separate identity per scope,
register the client yourself:

<CodeExample name="dotnet/scoped" />

Match the scope to the session's lifetime: an HTTP request scope ends with the
request. Do not combine this registration with `AddDarkWsClient`. For several
endpoints, use keyed registrations or application-owned instances.

## Platform support

Native AOT, trimming, .NET Framework, Unity, browser WebAssembly, and mobile lifecycle
integration are not certified.
