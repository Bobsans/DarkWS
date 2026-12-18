---
sidebar_position: 4
title: Filters and hooks
---

# Filters and hooks

Both servers have four extension points around requests and connections.
HTTP middleware still handles the initial WebSocket upgrade.

| Extension | Runs | Typical use |
| --- | --- | --- |
| Request filter | Around every well-formed request, including rejected ones | Metrics, tracing, logging |
| Scope initializer | Before each handler invocation | Prepare scoped services (tenant, current user) |
| Action filter | Around the bound handler | Permission checks, validation, error mapping |
| Connection hooks | On open, authentication change, and close | Presence, cleanup |

ASP.NET Core resolves filters and initializers from the message scope. Go
passes a separate `context.Context` through each request.

## Order of a request

1. The message is parsed. Malformed JSON and busy rejections are answered here,
   before any scope exists.
2. A message scope is created and **request filters** start, outermost first.
3. The action is looked up and authorization is checked; the payload is bound.
   Request filters see the resulting error if any check fails.
4. **Scope initializers** run in registration order.
5. **Action filters** run, outermost first, around the handler.
6. The handler runs and the response is written.

## Request filters

<CodeExample name="pipeline/request-filter" />

<SdkNotes lang="go" />

Register with `s.AddRequestFilter`. The request includes the ID, action name,
optional action metadata, raw JSON, connection ID and session snapshot.
`req.Action` is nil for an unknown action. Inspect public errors with
`errors.As` and `*server.ResponseError`. A filter that returns immediately
skips authorization and binding, so put permission checks in action filters.

<SdkNotes lang="csharp" />

Request filters see:

- unknown actions (`context.Action` is null), missing authorization, and invalid
  payloads as an `ErrorResponse` whose `Error` is the configured code;
- a failing scope initializer, action filter, or handler as the exception. DarkWS then
  answers with `RequestFailedError`, or with the `DarkWsException` response.

`DarkWsRequestContext` carries `RequestId`, the client's `ActionName`, the registered
`Action` (or null), `RawPayload`, `Session`, `Services`, and `CancellationToken`.

<SdkNotes end />

## Scope initializers

A scope initializer prepares per-request state before action filters run.

<CodeExample name="pipeline/scope" />

In Go, return the supplied context or a child derived from it. The next
initializer and the action receive that context. Use an outer filter with
`defer` for resources that need cleanup. In C#, `context.Action` describes the action.

## Action filters

Action filters wrap the handler after lookup, authorization, binding, and
initializers. They run in registration order, the first one outermost.

<CodeExample name="pipeline/action-filter" />

<SdkNotes lang="go" />

Use `SetActionMetadata` after registering the action. Keep shared metadata
immutable. The example uses the application's `hasRole` function to check
trusted claims in `Session.Value`. `action.Payload` is the decoded argument.
Treat it as read-only. Either return a result or call `next(ctx)` synchronously
once. You may inspect or replace the result. Use `server.Error` for public
failures. Unhandled errors and panics produce the configured generic error.

<SdkNotes lang="csharp" />

### ASP.NET Core filter contract

A filter may return its own `IResponse` without calling `next`, or inspect the
response or catch the exception from `next`. Call `next` at most once.

A marker attribute without values needs no scan of both lists:
`context.Action.HasAttribute<RequiresCardAttribute>()` checks the method and its handler class.

`DarkWsActionContext` exposes:

| Property | Meaning |
| --- | --- |
| `Action` | `DarkWsActionInfo`: `Name`, `HandlerType`, `Method`, method `Attributes`, class `HandlerAttributes`, `HasAttribute<T>()` |
| `RequestId` | The client's request id |
| `Payload` / `RawPayload` | The deserialized parameter and the received JSON |
| `Session` | The session captured for this request |
| `Services` | The message scope's service provider |
| `CancellationToken` | Cancelled when the connection stops |

Custom attributes such as `RequireRole` above are the supported way to add
declarative authorization, since `[Authorize]` fails registration.

<SdkNotes end />

## Context accessor

<SdkNotes lang="go" />

`server.RequestFromContext(ctx)` returns a request snapshot and a boolean.
`server.ActionFromContext(ctx)` becomes available after binding. Both return
false inside connection hooks. `server.ConnectionID(ctx)`,
`server.SessionFromContext(ctx)`, `server.Self(ctx)` and
`server.UpgradeRequest(ctx)` also work in hooks. The upgrade request is a copy
without a body. Avoid logging its headers and query parameters.

<SdkNotes lang="csharp" />

Scoped services can inject `IDarkWsContextAccessor` to read the current request:

| Property | Meaning |
| --- | --- |
| `Connection` | The current connection |
| `Session` | The session the action was authorized with |
| `HttpContext` | The upgrade request's context |
| `AspNetSession` | ASP.NET `ISession`, or null |
| `ConnectionAborted` | Cancelled when the connection stops |
| `Action` | The action being invoked; null in connection hooks |

The accessor is initialized only inside a message scope. Reading it from an ordinary
HTTP request or from the connection scope throws `InvalidOperationException`.

<SdkNotes end />

## Connection hooks

Register the callbacks you need before accepting sockets.

<CodeExample name="pipeline/hooks" />

<SdkNotes lang="go" />

`OnOpen` runs after registration. `OnAuthenticated` sees the new session
and receives the previous one before the command is acknowledged. Logout and
failed authentication that clears a session invoke it too. Keeping the old
session after a rejection skips it. Failure in either hook stops the connection.

`OnClose` runs after removal. Waiting for canceled actions and running close
hooks share one `ShutdownTimeout` (10 seconds by default). Observe the hook's
context deadline. An error in one close hook leaves subsequent hooks enabled.

<SdkNotes lang="csharp" />

| Hook | When |
| --- | --- |
| `OnOpenAsync` | After the connection is registered |
| `OnAuthenticatedAsync` | After `auth:` replaces the session, `logout` clears it, or a failed `auth:` clears it; `previousSession` is the old one and the current one may be null |
| `OnCloseAsync` | After the connection is removed from storage |

Rules for hooks:

- Use the `context` argument. An injected `IDarkWsContextAccessor` is not initialized
  in this scope.
- Hooks live in the upgrade request's scope for the whole connection. Resolve
  short-lived dependencies through `IServiceScopeFactory`.
- In `OnCloseAsync`, `context.ConnectionAborted` is the `ShutdownTimeout` deadline
  shared with the close handshake, so async cleanup can run until it expires.

<SdkNotes end />
