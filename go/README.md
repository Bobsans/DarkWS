# DarkWS for Go

Go 1.24 or later. This module implements [DarkWS WebSocket Protocol 1.0](https://github.com/Bobsans/DarkWS/blob/main/protocol/websocket.md)
with a Go client and a server that implements `http.Handler`. The client works
with Go and ASP.NET Core servers. Go servers accept the Go, .NET and browser clients.

## Try the local checkout

From a Go application beside the DarkWS repository, run the following commands
in the directory containing the application's `go.mod`.

```sh
go mod edit "-replace=github.com/Bobsans/DarkWS/go/v5=../DarkWS/go"
go get github.com/Bobsans/DarkWS/go/v5/client github.com/Bobsans/DarkWS/go/v5/server
```

After the first Go release, remove the local replacement with
`go mod edit "-dropreplace=github.com/Bobsans/DarkWS/go/v5"` and install the
published packages with `go get github.com/Bobsans/DarkWS/go/v5/client@latest`
or `go get github.com/Bobsans/DarkWS/go/v5/server@latest`.

## Serve requests

Save this example in `server/main.go` and run `go run ./server`. In another
terminal run the client below from a separate package.

```go
package main

import (
    "context"
    "log"
    "net/http"
    "time"

    "github.com/Bobsans/DarkWS/go/v5/server"
)

type Sum struct {
    Left  int `json:"left"`
    Right int `json:"right"`
}

func main() {
    s := server.New(nil)
    defer s.Close()

    server.Handle(s, "math:sum", func(ctx context.Context, input Sum) (int, error) {
        return input.Left + input.Right, nil
    }, server.AllowAnonymous)

    mux := http.NewServeMux()
    mux.Handle("/ws", s)
    app := &http.Server{
        Addr: "127.0.0.1:5000", Handler: mux,
        ReadHeaderTimeout: 5 * time.Second,
    }
    log.Print(app.ListenAndServe())
}
```

Actions require a session by default. To authenticate, pass a function with
signature `func(context.Context, *http.Request, string) (*server.Session, error)`
in `server.Options.Authenticate`. It runs at upgrade with the query token
(key `token` by default) and for each `auth:` command. Return a session with a
nonblank `ID` and optional `Groups` after validating credentials. Return
`nil, nil` for anonymous access. An error on upgrade returns HTTP 401 by default.
Set `AcceptAnonymousOnUpgradeAuthenticationException` only if anonymous fallback is intentional.
Failed reauthentication clears the session by default. Authorization and
`server.SessionFromContext(ctx)` use the session captured at request admission.

| ASP.NET Core | Go |
| --- | --- |
| Handler and action attributes | `server.Handle(s, "todo:add", fn)` |
| `[AllowAnonymous]` | `server.AllowAnonymous` as the final option |
| `Ok(result)`, `Ok()` | `return result, nil`, `return server.NoData{}, nil` |
| `Error(code, details)` | Return `server.Error(code, details)` as the error |
| `ConnectionAborted` | `ctx.Done()` |
| `Self` | `server.Self(ctx)` |
| `PublishAsync` | `s.Publish(ctx, target, action, data)` |
| `AddRequestFilter`, `AddActionFilter` | `s.AddRequestFilter`, `s.AddActionFilter` |
| `AddScopeInitializer` | `s.AddScopeInitializer` returning a child context |
| `AddConnectionHooks` | `s.AddConnectionHooks(server.ConnectionHooks{...})` |
| `IDarkWsConnections` | `s.Connections()` |

Use `server.NoData` as the input type for actions without arguments. For
optional input, a pointer accepts both missing data and explicit JSON null.
Use `json.RawMessage` to distinguish the two. Ordinary errors and panics return the generic
`darkws:error:request-failed` code. Use `server.Error` only for public details.

Broadcasts stay on this server by default. Select `All()`, `ToConnection(id)`,
`ToSession(id)`, `ToGroup(name)` or a group union. Members receive a single
copy even if several groups match. In a handler, for example:

```go
target := server.ToGroups("team", "room").ExceptConnection(server.ConnectionID(ctx))
err := s.Publish(ctx, target, "todo:added", todo)
```

Set `MaxConcurrentBroadcastSends` to bound writes per local publication (default 32).
Each recipient gets its own `BroadcastSendTimeout` (default 10 seconds) once
the socket writer is available. Cancellation stops new writes. Already started
writes retain their deadlines. The first local write error is returned after
the remaining recipients are served. Avoid retrying a partially delivered event.
Repeated `All()` broadcasts share a read-only list until membership changes.

`MarshalPayload` and `UnmarshalPayload` customize JSON inside `data`. The envelope
and Redis routing stay fixed. Use `s.SendText(ctx, id, text)` for a raw local
UTF-8 message when the peer explicitly supports it.

By default, the browser origin must match the request host and port.
An explicit `AllowedOrigins` list replaces this check before authentication.
Each socket allows 16 active requests, 16 queued requests, four extra command
slots and a separate intake of 20 messages. Requests wait 5 seconds for space
before a busy reply. Full intake or command overflow closes the socket (1008).
The input limit is 1 MiB. KeepAliveInterval and KeepAliveTimeout default to
30 seconds. Received data fragments reset the 2-minute ReceiveIdleTimeout.
Transport PONGs alone do not count as data.

## Connections and groups

`s.Connections()` provides local snapshots. `Find(id)` returns a connection
and a boolean. `GetAll()`, `GetBySession(id)` and `GetByGroup(name)` return
slices in unspecified order. Session and group lookups use indexes shared
with broadcast delivery. Redis forwards events between instances, while
each server manages its own memberships.

Inside an action, use the admitted session's snapshot to avoid applying
permissions to a different user after a concurrent login.

```go
func updateGroups(ctx context.Context, s *server.Server, groups []string) bool {
    conn, ok := server.ConnectionFromContext(ctx)
    if !ok || conn.Session == nil {
        return false
    }
    conn.Session.Groups = groups
    return s.Connections().Refresh(conn)
}
```

Only use trusted group names. Refresh replaces the group list, removes
duplicates and leaves the identity and claims unchanged. An empty list
removes all memberships. It returns false for a stale snapshot, invalid
group, anonymous or closing connection. Recheck the live session and its
permissions before retrying. Each successful refresh creates a new revision.
Already admitted requests keep their original session.

## Graceful shutdown

Use `s.CloseConnection(ctx, id)` to drain one local socket. When an action
requests its own close with its handler context, the method returns immediately
so the action can finish. Use `s.Disconnect(id)` to abort it instead.

Call `s.Shutdown(ctx)` from outside the handlers alongside HTTP shutdown.
The WebSocket server stops admission, waits for admitted actions and their
replies, closes sockets, waits for close hooks and releases its subscription.
The earlier of the context deadline and `ShutdownTimeout` (default 10 s)
limits the wait. Expiration cancels remaining actions and aborts sockets.
Handlers must observe cancellation. `s.Close()` remains the immediate stop.

```go
func shutdown(ctx context.Context, httpServer *http.Server, s *server.Server) error {
    httpDone := make(chan error, 1)
    go func() { httpDone <- httpServer.Shutdown(ctx) }()
    return errors.Join(s.Shutdown(ctx), <-httpDone)
}
```

## Filters and hooks

Register middleware before serving requests. Each filter may return early or
call `next(ctx)` once, synchronously. The first registered filter is outermost.

1. Request filters wrap every admitted request. They see unknown actions,
   denied calls and invalid arguments as `*server.ResponseError` via `errors.As`.
   Malformed envelopes, busy responses and session commands bypass the filters.
2. The server checks authorization and decodes the argument. Scope initializers
   then run in order, returning the supplied context or a child context.
3. Action filters run around the typed handler. Use them for authorization
   based on application metadata. Use an outer filter with `defer` for cleanup.

```go
// Register "message:delete" with server.Handle first.
s.SetActionMetadata("message:delete", "editor")
s.AddActionFilter(func(ctx context.Context, action server.ActionContext, next server.Next) (any, error) {
    role, required := action.Action.Metadata.(string)
    if required && (action.Session == nil || !hasRole(action.Session.Value, role)) {
        return nil, server.Error("auth:forbidden")
    }
    return next(ctx)
})
```

Supply `hasRole` using trusted session claims. Treat metadata, `Session.Value`
and bound payloads as read-only. `server.RequestFromContext(ctx)` exposes
request and connection IDs, the action name, metadata, session and raw JSON.
`server.ActionFromContext(ctx)` adds the bound argument after decoding.
Both return false in connection hooks. `server.UpgradeRequest(ctx)` returns
a copy without a body. Its headers and query parameters can be sensitive.

`OnOpen` runs after registration. `OnAuthenticated` receives the previous
session after replacement and before acknowledgement. It runs for logout and
failed login that clears a session. An error in either hook closes the socket.
`OnClose` runs after removal, with a fresh context. Canceled actions and
close hooks share a 10 s `ShutdownTimeout` by default. Keep callbacks safe
for simultaneous requests or connections and honor context cancellation.

## Redis and mixed clusters

Add the optional package with `go get github.com/Bobsans/DarkWS/go/v5/redis`.
Use the same literal channel on each Go server and in the ASP.NET Core
registration `.AddRedis("my-app:production")`. Use a separate channel per
application and environment. All nodes must agree on session IDs, group names,
action names and JSON payloads.

```go
package main

import (
    "context"
    "log"
    "net/http"
    "time"

    darkredis "github.com/Bobsans/DarkWS/go/v5/redis"
    "github.com/Bobsans/DarkWS/go/v5/server"
    "github.com/redis/go-redis/v9"
)

func main() {
    rdb := redis.NewClient(&redis.Options{
        Addr: "127.0.0.1:6379", MaxRetries: -1,
    })
    defer rdb.Close()
    s := server.New(nil)
    defer s.Close()

    bus, err := darkredis.New(rdb, "my-app:production", nil)
    if err != nil {
        log.Print(err)
        return
    }
    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    err = s.UseBackplane(ctx, bus)
    cancel()
    if err != nil {
        log.Print(err)
        return
    }

    // Register the application's actions before serving requests.
    mux := http.NewServeMux()
    mux.Handle("/ws", s)
    app := &http.Server{
        Addr: "127.0.0.1:5001", Handler: mux,
        ReadHeaderTimeout: 5 * time.Second,
    }
    log.Print(app.ListenAndServe())
}
```

`UseBackplane` waits for subscription acknowledgement. The context controls
startup only. Call it once before accepting sockets. Close the server before
closing the application-owned Redis client. Use a dedicated Redis client
with retries disabled for publications if duplicate sends are unacceptable.

Keep using `s.Publish`. A known local connection bypasses Redis. Other targets
go through Redis once, including local delivery via the publishing node's
subscription. A successful publish acknowledges submission. Delivery can be
lost during disconnection or overload and can complete out of order. Reload
authoritative state after a gap.

`darkredis.Options` defaults to 256 queued messages and a separate 1 MiB
envelope limit. Full queues drop the newest message. Inspect `bus.Stats()`
for received messages, drops by size or capacity, rejected publishes and
delivery errors. Use a trusted Redis deployment with channel permissions.

When using the backplane directly, a listener may close its own subscription.
Close cancels the delivery context and stops intake. In-flight listeners can
finish after Close returns and should observe cancellation.

## Typed backplanes

The original byte-oriented `server.Backplane` and `s.UseBackplane(ctx, bus)`
remain supported. For a transport that works with Go values, implement
`server.MessageBackplane` and call `s.UseMessageBackplane(ctx, bus)`. Each server
accepts one registration. The transport must deliver publications to its own
subscriber too. Subscribe waits for readiness, takes a setup context and returns
an `io.Closer` that stops delivery. Avoid modifying payload buffers after sending.

Use `server.AsMessageBackplane(raw)` to work with an existing byte transport
such as the Redis adapter. A publisher can use the typed interface directly.

```go
func publishUpdate(ctx context.Context, bus server.MessageBackplane) error {
    msg := server.BroadcastMessage{
        Target: server.ToGroups("team", "room").ExceptSession("guest"),
        Action: "room:changed",
        Data:   json.RawMessage(`{"revision":7}`),
    }
    if err := msg.Validate(); err != nil {
        return err
    }
    return bus.Publish(ctx, msg)
}
```

`json.Marshal` and `json.Unmarshal` on `server.BroadcastMessage` implement
[Redis Protocol 1.0](https://github.com/Bobsans/DarkWS/blob/main/protocol/redis.md).
`Target.Type()`, `ID()`, `Groups()` and `Exclusions()` expose routing information.
Use nil `Data` to omit the field or `json.RawMessage("null")` for JSON null.
The codec rejects invalid selectors and duplicate or unknown envelope and
exclusion keys. Keep custom application fields inside `data`.

## Diagnostics

Pass a `*slog.Logger` to `server.Options.Logger`, `client.Options.Logger` or
`darkredis.Options.Logger`. A nil logger disables SDK logging. Configure
debug level to see normal requests and connection transitions.

```go
logger := slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelDebug}))
s := server.New(&server.Options{Logger: logger})
defer s.Close()
stats := s.Stats()
logger.Info("server snapshot", "active", stats.ActiveConnections, "failed", stats.Failed)
```

Server request records contain the registered action name (a fixed placeholder
for unknown actions), generated connection ID, outcome and duration. The SDK
omits raw errors, panic values, peer close reasons, credentials, request IDs
and message contents. Application callbacks and driver logs are separate.

- `s.Stats()` reports active connections and requests, cumulative outcomes and
  total processing time, overload, authentication and hook failures, writes and
  backplane activity. Malformed and busy requests are counted before dispatch.
  Deliveries count local socket writes, not client acknowledgements.
- `c.Stats()` reports state, pending calls, subscriptions, connections, retries,
  reply timeouts, notifications, overflows and background errors. Request errors
  count logical call failures before typed result decoding.
- `bus.Stats()` reports cumulative Redis counters. `bus.Metrics()` returns
  exportable snapshots with `Name`, `Channel`, optional `Reason` and `Value`.
  The .NET names are `darkws.redis.received`, `darkws.redis.dropped`
  (capacity or oversize) and `darkws.redis.rejected`. Go also reports
  `darkws.redis.published`, `darkws.redis.publish_errors` and
  `darkws.redis.delivery_errors`. Use non-sensitive channel names.

Reading snapshots never resets the counters. Concurrent work can advance
individual counters during a read. Export deltas or cumulative values according
to the monitoring system's counter semantics.

## Send a request

This example assumes an anonymous `math:sum` action returning an integer.
Use your server's endpoint and payload schema.

```go
package main

import (
    "context"
    "fmt"
    "log"
    "time"

    "github.com/Bobsans/DarkWS/go/v5/client"
)

func main() {
    ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
    defer cancel()

    c, err := client.Dial(ctx, "ws://localhost:5000/ws", nil)
    if err != nil {
        log.Fatal(err)
    }
    defer c.Close()

    result, err := client.Request[int](ctx, c, "math:sum", map[string]int{
        "left": 2, "right": 3,
    })
    if err != nil {
        log.Print(err)
        return
    }
    fmt.Println(result)
}
```

- `client.Request[T]` decodes the JSON result. A missing result returns
  `client.ErrNoData`. Use a pointer type for nullable values. An explicit
  null for an ordinary scalar such as `int` returns a decoding error.
- `c.Call(ctx, "todo:clear")` returns the raw JSON result. An omitted result
  is nil. Explicit null is the four bytes `null`. Omitting the last argument
  leaves out request data. Passing `nil` sends explicit null.
- Use `errors.As(err, &response)` with `var response *client.ResponseError`
  to inspect the server's `Code` and optional raw JSON `Data`.

## Request policies and one-way writes

Retries are off by default. Enable them only for idempotent actions. The
server might already have executed an operation when its reply is lost.

```go
reader, err := client.New(endpoint, &client.Options{
    RequestOptions: func(action string) client.RequestOptions {
        if action == "item:read" {
            return client.RequestOptions{
                ConnectionClosedRetries: 1,
                RetryJitter: 250 * time.Millisecond,
            }
        }
        return client.RequestOptions{}
    },
})
if err != nil {
    return err
}
defer reader.Close()
item, err := client.RequestWithOptions[Item](ctx, reader, "item:read",
    client.RequestOptions{Timeout: 5 * time.Second, TimeoutRetries: 1},
    map[string]int{"id": 42})
if err != nil {
    return err
}
fmt.Println(item)
```

`Call` and `Request[T]` also use the action policy. The client evaluates it
once and serializes the payload once. `CallWithOptions` and
`RequestWithOptions[T]` override nonzero fields. Use `DisableRetries: true`
to clear both budgets, or `Timeout: client.NoTimeout` to wait for the caller's
deadline instead of an SDK response timeout.

Connection loss and connection wait timeouts use `ConnectionClosedRetries`.
Reply timeouts use `TimeoutRetries`. Each attempt gets a new ID and a fresh
reply deadline. One logical request occupies one pending slot. `RetryJitter`
sets the upper bound for a random pause before each extra attempt.
Caller cancellation, explicit disconnect, close, protocol errors, rejected
credentials and server errors stop retries. A connection retry can open a new
socket even when `DisableReconnect` disables background recovery.

`Options.Query` accepts `func(context.Context) (url.Values, error)`. It runs
before every upgrade, including retries, and appends escaped values to the
original URL. Avoid repeating a credential key already present in the URL.
An error ends the cycle with `ErrConfiguration` without exposing its text.

For a write without waiting for a reply use `c.SendAction(ctx, "audit:seen", data)`.
It generates a request ID and ignores the reply, including rejection. Use
`c.Send(ctx, value)` for JSON or `c.SendText(ctx, text)` for unquoted UTF-8.
Use `Authenticate` and `Logout` for session commands. One-way sends never
retry or occupy pending slots. Success confirms only the local write.

## Receive broadcasts

Subscribe before sending the request that triggers a notification. Read the
channel until it closes or the caller cancels.

```go
updates, err := client.Subscribe[Todo](c, "todo:added")
if err != nil {
    return err
}
defer updates.Close()
select {
case data, ok := <-updates.C:
    if !ok {
        return updates.Err()
    }
    fmt.Println(data)
case <-ctx.Done():
    return ctx.Err()
}
```

Typed subscriptions decode in order outside the socket reader. Missing or
incompatible data produces a `*client.NotificationError` via `OnError` and
skips the affected event. The next valid event can still be received. Use
`c.Subscribe(action)` for raw JSON or actions without data. Close a typed
subscription when leaving the receive loop so the decoder can stop.

Subscriptions survive reconnects. A full buffer closes just that subscription
with `client.ErrSlowConsumer`. Broadcasts missed during disconnection or overflow
are not replayed. Refresh application state after a gap.

## Authentication and lifecycle

Use `client.New` for lazy setup. You can register subscriptions before
connecting. The first call or `Connect(ctx)` starts the shared connection.
`client.Dial` combines creation and the initial wait for readiness.

Temporary first connection failures follow the same reconnect policy as later drops. Set `DisableReconnect` to fail immediately. The control timeout begins after sending. `OnMessage` observes all broadcasts after automatic login. `OnSend` receives action and ID metadata. The `Sent` field on a request's connection error indicates possible delivery across attempts.

Use `AllowAnonymous` only for optional login. A missing token skips login. A failed provider or rejected token fails waiting calls, then allows new calls on the open socket. Use `New` and `Connect` to retain this client because `Dial` closes on initial failure. `LenientProtocol` ignores malformed JSON text while preserving size limits. `AnyMessagePong` accepts inbound traffic in place of a literal pong.

```go
c, err := client.New(endpoint, &client.Options{
    OnStateChanged: func(change client.StateChange) {
        log.Printf("DarkWS %s -> %s", change.Previous, change.State)
    },
    OnError: func(err error) {
        log.Printf("DarkWS background error: %v", err)
    },
})
if err != nil {
    return err
}
defer c.Close()
if err := c.Connect(ctx); err != nil {
    return err
}
```

`State()` reports `Disconnected`, `Connecting`, `Connected`, `Reconnecting`
or `Closed`. Connected means that any required authentication has completed.
Observers run in order, outside the socket loop. Keep them short. Background
errors are bounded by `SubscriptionBuffer`. State changes are never dropped.

- Concurrent callers share the connection attempt. Canceling a wait for
  `Connect` or `Reconnect` affects only that caller.
- `Reconnect(ctx)` skips the backoff or replaces an opening attempt. It keeps
  a healthy socket. Only calls with an explicit retry policy can be replayed.
- `Disconnect(ctx)` stops recovery and pending calls, keeping subscriptions.
  Call `Connect(ctx)` or `Reconnect(ctx)` explicitly to start another cycle.
- `Close()` permanently closes the client and releases its subscriptions.

Pass `&client.Options{Token: loadToken}` to Dial, where
`loadToken(context.Context) (string, error)` fetches current credentials.
Dial waits for `auth:success`. On reconnect, queued calls wait for authentication.
Rejected automatic credentials stop recovery by default. After updating the provider,
use `Connect(ctx)` on an existing client or dial again if initial Dial failed.
Manual `c.Authenticate(ctx, token)` never caches
the token. Once `c.Logout(ctx)` obtains a pending slot, the provider stays
disabled until the next successful manual login, even if the acknowledgement
is lost. A logout rejected with `ErrBusy` leaves the provider unchanged.
Manage cookies, headers and URL credentials separately.

HTTP 401 and 403 end automatic reconnect with `ErrAuthentication`. Exceeding
the incoming message limit ends it with `ErrProtocol`. Inspect errors with
`errors.Is`. Dial errors omit endpoint URLs and token provider messages.

The client accepts concurrent calls. Use a context deadline per operation.
The Dial context controls setup only. Use `defer c.Close()` for the established
connection. `c.Done()` closes when the current cycle stops, including an
explicit disconnect. Automatic reconnects stay in that cycle. Read `c.Err()`
before explicitly starting a new cycle, then obtain its new Done channel.
Use `Close` to release subscriptions when you stop using the client.

Use `errors.As` with `*client.TimeoutError` to inspect `Stage` (connection,
send, response, control, pong or close). SDK deadlines still match
`context.DeadlineExceeded`. A `*client.ConnectionError` carries `HTTPStatus`,
`CloseStatus` and `CloseReason` when available. Treat peer-provided reasons as
application data. A `*client.ResponseError` includes `RequestID` and `Action`.

| Option | Default |
| --- | --- |
| ConnectTimeout, ControlTimeout | 30 s each |
| SendTimeout | 30 s including the wait for the socket writer |
| RequestTimeout | 60 s after a successful send |
| CloseTimeout | 5 s maximum wait for the close handshake |
| PingInterval, PongTimeout | 30 s idle before ping, 30 s for text pong |
| ReconnectDelay | 1 s initial upper bound, doubles up to 30 s, randomized between half and full delay |
| MaxMessageBytes | 1 MiB incoming |
| MaxPending | 256 requests and manual session commands combined, then `client.ErrBusy` |
| SubscriptionBuffer | 256 messages per subscription |

Use `client.NoTimeout` to disable a request, control, send or pong deadline.
`MaxMessageBytes: -1` removes the SDK read limit.
Both incoming and outgoing traffic restart the idle interval. By default,
only a text pong satisfies a ping. Set `DisableReconnect` or
`DisableHeartbeat` to opt out. By default, calls already sent
fail on transport loss. They may have executed on the server. Retry only
idempotent operations. A request context bounds the entire call. Cancellation
before a write drops the queued request. After a write starts, the caller can
stop waiting while the shared socket finishes the write under its own deadline.
If a session command times out after writing starts, the client discards the
socket to prevent a late acknowledgement from completing a later login or logout.

## Testing handlers

Import the Go testing package as `dwtest` to avoid a name collision with
the standard library. Save the example in a file ending in `_test.go`.

```go
package example_test

import (
    "context"
    "testing"

    "github.com/Bobsans/DarkWS/go/v5/server"
    dwtest "github.com/Bobsans/DarkWS/go/v5/testing"
)

func TestDouble(t *testing.T) {
    host := dwtest.NewHost(nil)
    defer host.Close()
    server.Handle(host.Server, "math:double", func(ctx context.Context, n int) (int, error) {
        err := host.Server.Publish(ctx, server.Self(ctx), "calculated", n)
        return 2 * n, err
    })

    conn, err := host.CreateConnection(&server.Session{ID: "alice"})
    if err != nil {
        t.Fatal(err)
    }
    value, err := dwtest.Request[int](t.Context(), conn, "math:double", 21)
    if err != nil || value != 42 {
        t.Fatalf("got %d, error %v", value, err)
    }
    if len(host.Broadcasts()) != 1 || len(conn.SentMessages()) != 2 {
        t.Fatal("expected a notification and a reply")
    }
}
```

Supply nil for an anonymous connection. Use `host.Invoke(ctx, conn, id, action, ...)`
for an explicit ID or `host.Request(ctx, conn, action, ...)` for a generated ID.
Both return a raw `Response` whose `Error` field reports a server rejection.
`dwtest.Request[T]` returns client-style errors. Omitted payloads and explicit
nil remain distinct. Cancellation can end a request without a response.

The host runs the real request and action filters, authorization and binding.
It captures broadcasts, including ones without recipients, and delivers to
local connections. Use `CreateScope` for direct handler tests. Upgrade
authentication, hooks, WebSocket controls, network limits and external
backplanes require integration tests. Use `server.NewLocal` with a custom
sink for low-level simulation without capturing every message.

## Tests

Run `go test ./...` and `go run ./internal/apicheck` from this directory.
The [public API baseline](public-api.txt) covers all public Go packages.
The Kestrel test requires the .NET
fixture and skips when run standalone. From the repository root run
`dotnet test DarkWS.Client.Test --filter FullyQualifiedName~GoClientTests`
to start Kestrel and invoke Go against each supported .NET runtime.
Use `dotnet test DarkWS.Client.Test --filter FullyQualifiedName~GoServerTests`
for the reverse direction, including a TypeScript-to-.NET group broadcast
through the Go server. Install the browser tools with `npm ci --prefix packages/darkws`.

With Docker running, use
`dotnet test DarkWS.Redis.Test --filter FullyQualifiedName~GoAndDotNetDeliverBroadcastsThroughRedisAsync`
to launch Redis, Kestrel and the Go server. The mixed test skips without this fixture.
