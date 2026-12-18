<div align="center">

<img src="assets/icon.svg" alt="DarkWS logo" width="128">

# DarkWS

[![CI](https://github.com/Bobsans/DarkWS/actions/workflows/ci.yml/badge.svg)](https://github.com/Bobsans/DarkWS/actions/workflows/ci.yml)
[![Coverage](https://img.shields.io/badge/coverage-94%25%2B-brightgreen)](https://bobsans.github.io/DarkWS/performance)
[![.NET](https://img.shields.io/badge/.NET-8%20%7C%209%20%7C%2010-512BD4?logo=dotnet)](https://dotnet.microsoft.com/)
[![NuGet](https://img.shields.io/nuget/v/DarkWS.svg?label=NuGet)](https://www.nuget.org/packages/DarkWS)
[![NuGet Redis](https://img.shields.io/nuget/v/DarkWS.Redis.svg?label=NuGet%20Redis)](https://www.nuget.org/packages/DarkWS.Redis)
[![npm](https://img.shields.io/npm/v/darkws.svg?label=npm)](https://www.npmjs.com/package/darkws)
[![Docs](https://img.shields.io/badge/docs-bobsans.github.io%2FDarkWS-blue)](https://bobsans.github.io/DarkWS/)
[![License](https://img.shields.io/github/license/Bobsans/DarkWS)](LICENSE)

**Typed requests and real-time broadcasts over WebSockets. Run a server in
ASP.NET Core or Go and connect from the browser, .NET or Go.**

**[Documentation](https://bobsans.github.io/DarkWS/)** ·
**[Документация на русском](https://bobsans.github.io/DarkWS/ru/)** ·
[Getting started](https://bobsans.github.io/DarkWS/getting-started) ·
[Build a chat](https://bobsans.github.io/DarkWS/guides/chat)

</div>

Write a handler, call it from the browser, await the result. Push updates to one
user, a group, or everyone, on one server or a cluster. No hubs, no negotiation
endpoint, no code generation: plain JSON over one socket.

## In 30 seconds

Server:

```csharp
builder.Services.AddDarkWs(options => options.AllowedOrigins.Add("https://app.example.com")).AddHandlersFromAssemblyContaining<Program>();
app.UseWebSockets();
app.MapDarkWs("/ws");

// Actions require a signed-in user; the ASP.NET Core identity (cookie, JWT) is used by default.
[Handler("todo")]
public sealed class TodoHandler(TodoStore store) : HandlerBase {
    [Action("add")]
    public async Task<IResponse> AddAsync(NewTodo input) {
        var todo = await store.AddAsync(input.Title, ConnectionAborted);
        await PublishAsync(BroadcastTarget.All, "todo:added", todo);
        return Ok(todo);
    }
}
```

Browser:

```ts
import DarkWs from "darkws";

const client = new DarkWs({ secure: true, path: "/ws" }).connect();

const todo = await client.request<Todo>("todo:add", { title: "Ship it" });
client.onAction<Todo>("todo:added", todo => render(todo));
```

.NET:

```csharp
await using var client = new DarkWsClient(new Uri("wss://example.com/ws"));
var todo = await client.RequestAsync<Todo>("todo:add", new { title = "Ship it" });
using var subscription = client.On<Todo>("todo:added", Render);
```

Go ([local setup](go/README.md), using an already connected client):

```go
todo, err := client.Request[Todo](ctx, c, "todo:add", map[string]string{"title": "Ship it"})
```

## Why DarkWS

- **Request/response, not just messages.** Every call gets a typed result or a
  typed error code. Responses are correlated by id, so many requests share one
  socket and may complete in any order.
- **Feels like ASP.NET Core.** Handlers get constructor injection and a fresh DI
  scope per request, the ASP.NET identity works out of the box, and options use the
  standard Options pipeline with startup validation.
- **Targeted broadcasts.** Send to everyone, one connection, every tab of a user, or
  a union of groups with the caller excluded, serialized once for all recipients.
- **Scale out in one line.** `.AddRedis("my-app:prod")` fans broadcasts out across
  instances. Handler code does not change.
- **Safe by default.** Actions require authentication unless marked
  `[AllowAnonymous]`. Message size, concurrency, queue length, and send time are
  bounded per connection; origins can be restricted; handler exceptions never leak
  to clients.
- **Resilient clients.** Clients reconnect with backoff, use heartbeats and
  restore the session before sending queued requests. The browser and .NET
  clients also offer opt-in retries for idempotent calls.
- **Testable.** `DarkWS.Testing` and the [Go test host](go/README.md#testing-handlers)
  run actions through the real pipeline, including
  authorization, filters, and broadcasts, without a server or a socket.
- **A protocol you can read.** Four JSON shapes and three text commands. Write a
  client for another platform in an afternoon.
- **Small.** The browser client has zero runtime dependencies.

## Compatibility

| Client | ASP.NET Core server | Go server |
| --- | --- | --- |
| Browser (TypeScript tested through Node.js) | Tested | Tested |
| .NET 8, 9 and 10 | Tested | Tested |
| Go | Tested | Tested |

The [Go server](go/README.md#serve-requests) and ASP.NET Core can share a
[Redis Pub/Sub channel](go/README.md#redis-and-mixed-clusters). Both resolve
connection, session and group targets on their own sockets.

All official packages ship together under one release number. For mixed
deployments, compare the [WebSocket protocol](protocol/websocket.md) between
clients and servers and the [Redis protocol](protocol/redis.md) between
servers. Within a protocol major, both upgrade directions support the common
features. See the [current versions](version.json) and
[upgrade policy](protocol/compatibility.md).

## Fast

Broadcasting to 1 000 local recipients takes about **0.14 ms and 12 KB** of
allocation, because the payload is serialized once and written to all sockets in
parallel (.NET 10, Ryzen 7 3700X, in-memory transport).

| Recipients | Serialize per recipient | DarkWS fanout |
| ---: | ---: | ---: |
| 100 | 0.27 ms | 0.02 ms |
| 1 000 | 2.90 ms | 0.14 ms |
| 10 000 | 6.04 ms | 2.20 ms |

Full numbers and methodology: [Performance](https://bobsans.github.io/DarkWS/performance).

See the [Go and .NET comparison](benchmarks/README.md#go-and-net-comparison)
for a separate run with identical JSON inputs and in-memory recipients.

## Tested

| | |
| --- | --- |
| .NET tests | Run on .NET 8, 9, and 10, including browser interoperability tests |
| Browser client tests | Vitest with simulated timers and real-server tests through Node.js |
| Go client tests | Go unit tests and live Kestrel interoperability on .NET 8, 9 and 10 |
| Go server tests | Shared protocol transcript, Go client and live browser-to-.NET group delivery through Node.js |
| Line coverage | 93.2–100% per package, gated at 90% |
| Branch coverage | 91.7–100% per package, gated at 80% |
| Redis | Go and ASP.NET Core exchanging broadcasts over real Redis with StackExchange.Redis 2.13 and 3.2 |
| Packages | NuGet: clean installed-consumer smoke tests. npm: clean prepack build and required tarball file checks |
| Public API | .NET PublicApiAnalyzers and a reviewed Go API snapshot checked in CI |

The npm package gate checks the packaged `dist` files and declarations. It does not
install the tarball or test package-name resolution through its exports/types.

## Packages

| Package | | Purpose |
| --- | --- | --- |
| `DarkWS` | [![NuGet](https://img.shields.io/nuget/v/DarkWS.svg)](https://www.nuget.org/packages/DarkWS) | ASP.NET Core server with an in-memory backplane |
| `DarkWS.Redis` | [![NuGet](https://img.shields.io/nuget/v/DarkWS.Redis.svg)](https://www.nuget.org/packages/DarkWS.Redis) | Redis backplane for multi-instance deployments |
| `DarkWS.Client` | [![NuGet](https://img.shields.io/nuget/v/DarkWS.Client.svg)](https://www.nuget.org/packages/DarkWS.Client) | Async .NET client |
| `DarkWS.Client.DependencyInjection` | [![NuGet](https://img.shields.io/nuget/v/DarkWS.Client.DependencyInjection.svg)](https://www.nuget.org/packages/DarkWS.Client.DependencyInjection) | Microsoft DI registration for the .NET client |
| `DarkWS.Testing` | [![NuGet](https://img.shields.io/nuget/v/DarkWS.Testing.svg)](https://www.nuget.org/packages/DarkWS.Testing) | Test handlers without sockets |
| `darkws` | [![npm](https://img.shields.io/npm/v/darkws.svg)](https://www.npmjs.com/package/darkws) | Dependency-free browser client with TypeScript types |
| `github.com/Bobsans/DarkWS/go/v5/client` | [Go module](go/README.md) | Go 1.24+ client |
| `github.com/Bobsans/DarkWS/go/v5/server` | [Go module](go/README.md#serve-requests) | Go 1.24+ HTTP handler |
| `github.com/Bobsans/DarkWS/go/v5/redis` | [Go module](go/README.md#redis-and-mixed-clusters) | Redis backplane for Go and mixed clusters |
| `github.com/Bobsans/DarkWS/go/v5/testing` | [Go module](go/README.md#testing-handlers) | Handler tests without sockets or Redis |

```bash
dotnet add package DarkWS
npm install darkws
```

The .NET packages target .NET 8, 9, and 10. Native AOT and trimming are not
supported.

## Learn more

- [Getting started](https://bobsans.github.io/DarkWS/getting-started)
- [Handlers and actions](https://bobsans.github.io/DarkWS/server/handlers) ·
  [Authentication and sessions](https://bobsans.github.io/DarkWS/server/authentication) ·
  [Broadcasts](https://bobsans.github.io/DarkWS/server/broadcasts) ·
  [Redis](https://bobsans.github.io/DarkWS/server/redis)
- [Browser client](https://bobsans.github.io/DarkWS/clients/browser) ·
  [.NET client](https://bobsans.github.io/DarkWS/clients/dotnet)
- [Protocol](https://bobsans.github.io/DarkWS/protocol) ·
  [Security](https://bobsans.github.io/DarkWS/security) ·
  [Upgrading to 5.0](https://bobsans.github.io/DarkWS/upgrading)
- [Changelog](CHANGELOG.md)

## Contributing

Issues and pull requests are welcome. See [docs/development.md](docs/development.md)
for building, testing, and releasing, and [SECURITY.md](SECURITY.md) for reporting
vulnerabilities privately.

## License

[MIT](LICENSE)
