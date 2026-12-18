---
sidebar_position: 8
title: Go server
---

# Go server

The Go server implements `http.Handler`. Mount it on your existing router or
use the example below with Go 1.24+. For [local setup](../clients/go.md),
add `go get github.com/Bobsans/DarkWS/go/v5/server` after the module replacement.

<CodeExample name="start/server" />

Call `math:sum` from the [Go client](../clients/go.md), [browser](../clients/browser.md)
or [.NET](../clients/dotnet.md) using the same JSON object.

## Actions and authentication

Register typed functions with `server.Handle`. Use `server.NoData` for no input
or no output. Return a nil pointer for explicit JSON null. Return
`server.Error(code, details)` to expose an application error. Ordinary errors
and panics produce `darkws:error:request-failed`. An optional pointer argument
is nil for both missing data and JSON null. Use `json.RawMessage` to distinguish them.

Actions require authentication unless marked `server.AllowAnonymous`. Supply
`server.Options.Authenticate` to validate the upgrade request or an `auth:`
token. Return a `*server.Session` with an ID and optional groups, or `nil, nil`
for anonymous access. Upgrade errors produce HTTP 401 unless you opt into anonymous fallback with
`AcceptAnonymousOnUpgradeAuthenticationException`. Configure
`AllowedOrigins` for cross-origin browser clients.

Use `server.SessionFromContext(ctx)` for the session captured when the request
was admitted. Later logins and logout cannot change it. Observe `ctx.Done()`
to stop work when the socket closes.

Use [filters and hooks](pipeline.md) to inspect raw requests, initialize
per-call context, authorize bound actions and track session changes.

## Payloads and direct writes

Set `MarshalPayload` and `UnmarshalPayload` to customize JSON inside `data`.
The SDK owns envelope fields. A missing input still follows the Go type's
nil semantics. Use `s.SendText(ctx, id, text)` for a local UTF-8 write without
an envelope. Use `Publish` for DarkWS clients and cross-server notifications.

## Diagnostics

Set `server.Options.Logger` to a `*slog.Logger` for structured logging. It is
disabled by default. At debug level request records include the registered
action name, generated connection ID, outcome and duration. Unknown actions
use a fixed placeholder. DarkWS omits payloads, credentials and error text.

<CodeExample name="server/diagnostics" />

`s.Stats()` reads active connections and requests, cumulative request outcomes,
dispatch time, hook errors, queue pressure and local deliveries. A delivery
counts a successful socket write. Reading the snapshot never resets counters.

## Broadcasts

Use `server.Self(ctx)`, `All()`, `ToConnection(id)`, `ToSession(id)` or
`ToGroup(name)`. Group unions deliver once per connection. The first group target excludes the caller.

<CodeExample name="server/exclude" />

Broadcasts stay local by default. [Connect Redis](./redis.md#go) to reach
clients on other Go or ASP.NET Core instances. Use [the connection registry](broadcasts.md#connections-and-groups)
to update local groups without reconnecting.

## Graceful shutdown

Use `s.CloseConnection(ctx, id)` to drain one socket or `s.Disconnect(id)` to
abort it. A handler can request its own close using its context and still reply.
Call `s.Shutdown(ctx)` from outside handlers alongside `http.Server.Shutdown`.
It stops new upgrades and requests, lets admitted calls reply, closes sockets,
waits for close hooks and releases the backplane subscription. The earlier of
the caller deadline and `ShutdownTimeout` (10 s by default) bounds the wait.
On timeout, remaining connections are aborted. Use `s.Close()` for an immediate stop.
See the [Go SDK guide](https://github.com/Bobsans/DarkWS/blob/main/go/README.md#graceful-shutdown).
