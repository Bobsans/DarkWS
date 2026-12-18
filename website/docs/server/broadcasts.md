---
sidebar_position: 3
title: Broadcasts
---

# Broadcasts

A broadcast is a server-initiated message with an action name and optional data.
Clients receive it as `{ "id": "@", "action": "…", "data": … }`.

Call `s.Publish` in Go. In C#, call `PublishAsync` from a handler or inject `IBroadcaster` into a service.

<CodeExample name="server/notify" />

`PublishAsync(target, action)` sends no `data` field. The overloads with data always
write it, as JSON `null` for a null value, regardless of `JsonOptions.DefaultIgnoreCondition`.

## Targets

Omit the last argument to `s.Publish` for no data or pass `nil` for JSON null.

| C# | Go | Recipients |
| --- | --- | --- |
| `BroadcastTarget.All` | `server.All()` | Every connection |
| `BroadcastTarget.Connection(id)` | `server.ToConnection(id)` | One connection |
| `BroadcastTarget.Session(id)` | `server.ToSession(id)` | Every connection of one session, such as all tabs of a user |
| `BroadcastTarget.Group(name)` | `server.ToGroup(name)` | Connections whose session lists the group |
| `BroadcastTarget.Groups(names)` | `server.ToGroups(names...)` | The union of several groups, once per connection |
| `Self` (in handlers) | `server.Self(ctx)` | The calling connection |

Group targets can exclude recipients:

<CodeExample name="server/exclude" />

- `ExceptConnection` skips one connection, typically the caller.
- `ExceptSession` skips every connection of a session.
- When both are set, a connection matching either is skipped.
- `All`, `Connection`, and `Session` do not take exclusions.

`Groups` reads its sequence once and removes duplicates. Its group snapshot is
immutable, including through collection casts, and stays stable in `Except` copies.
Changing the original list does not change the target. An empty sequence publishes
nothing, and unknown groups have no recipients. Null collections and blank ids,
group names, or action names are rejected with an argument exception. An already
cancelled token throws before publishing.

## Delivery semantics

- **Selection** uses one snapshot of the group and session indexes.
- **Serialization** happens once per broadcast; all recipients share the same bytes.
- **Local delivery** runs up to `MaxConcurrentBroadcastSends` writes per publication
  (default 32). Each recipient gets its own `BroadcastSendTimeout` (10 seconds)
  after acquiring the socket writer. A timeout aborts that socket. Other writes
  continue. Both SDKs report the first write error after dispatch finishes.
  A partial failure can leave some recipients updated. Avoid blind retries.
- **Order** on one connection is not guaranteed. Include a version or sequence number
  in the data when order matters.
- **Cancellation** stops new local writes. Writes already started retain their deadlines.
- **Completion**: with the in-memory backplane `PublishAsync` completes after local
  delivery; with Redis it completes when Redis accepts the message.
- **Local connection targets**: a `Connection` target (including `Self`) whose
  connection is on this instance skips the backplane. `PublishAsync` then completes
  after the socket write, bounded by `BroadcastSendTimeout`, so a handler that awaits
  it delivers the notification before its own response. An id that is not local goes
  through the backplane, because the connection may live on another instance.
- **No replay**: a client that is disconnected misses the broadcast. Treat
  broadcasts as change notifications and have clients reload state after reconnecting.

## Connections and groups

Use `s.Connections()` in Go or inject `IDarkWsConnections` in ASP.NET Core.

<CodeExample name="server/connections" />

| Member | Purpose |
| --- | --- |
| `Find(id)` | A snapshot and a boolean in Go, a connection or null in C# |
| `GetAll()` | Every connection on this instance |
| `GetBySession(id)` | Connections of one session |
| `GetByGroup(name)` | Members of one group |
| `Refresh(connection)` | Updates local group membership and indexes |

Go returns independent snapshots. Change `conn.Session.Groups` using trusted
application data, then call `s.Connections().Refresh(conn)`. Only groups change.
An empty list clears membership. A stale snapshot cannot overwrite a newer
refresh, a logout or a new login, even with the same session ID. If Refresh
returns false, check the current identity and permissions before retrying.
In an action, `server.ConnectionFromContext(ctx)` captures the admitted revision.

In ASP.NET Core groups are snapshotted when a connection is added and after each re-authentication.
If your session exposes groups that change independently, call `Refresh(connection)`
afterwards. It returns false for a closed or unregistered connection, so a refresh
that races with disconnect cannot register it again.

For a conditional update in ASP.NET Core, resolve `DarkWsServer` and call
`server.CaptureSession(Connection.Id, Session)` inside an authenticated handler.
Pass an immutable copy with the new groups to `snapshot.TryRefresh(copy)`.
Keep the same session type, ID and principal instance. A missing snapshot or
a false result means you must recheck the session before retrying.

These lookups see only the current instance. With Redis, broadcasts still reach
connections on every instance.

## Backplanes

### Go

Implement `server.MessageBackplane` and register it with
`s.UseMessageBackplane(ctx, bus)`. Its `Publish` method accepts a
`server.BroadcastMessage`. The transport delivers to all subscribers,
including the publishing node. `Subscribe` waits for readiness and returns
an `io.Closer`. Its context limits setup. Register one transport per server.

<CodeExample name="server/backplane" />

The existing byte interface works with `s.UseBackplane(ctx, raw)`. Wrap it in
`server.AsMessageBackplane(raw)` for typed access. The validated JSON codec
preserves omitted data and explicit null and rejects ambiguous routing fields.
Keep application-specific fields inside `data`. Inspect the target with
`Type()`, `ID()`, `Groups()` and `Exclusions()`.

### ASP.NET Core

The broadcaster hands every message, except one for a local connection target, to an
`IDarkWsBackplane`, which delivers it to each server instance. The default in-memory backplane serves one instance.
For several instances, use the [Redis backplane](redis.md). Handler code does not
change when the backplane changes.

A custom backplane implements `PublishAsync(BroadcastMessage)`, `SubscribeAsync(listener)`,
and `UnsubscribeAsync()`. Register it as a singleton `IDarkWsBackplane` with
`services.Replace(...)`, or with `AddSingleton` before calling `AddDarkWs()`.

For a byte transport derive from `RawDarkWsBackplane`. The adapter uses
`BroadcastCodec.Encode` and `BroadcastCodec.Decode` to validate Redis 1.0 routing
and preserve missing versus null payloads.

If you construct a `BroadcastMessage` directly, keep its caller-supplied group list
unchanged while the message is in use; that low-level DTO does not copy the list.
