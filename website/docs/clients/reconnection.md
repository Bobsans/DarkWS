---
title: Reconnection
---

# Reconnection

A new socket restores transport. A sent request can fail even if the server completed it. Refresh state, restore credentials and retry only idempotent operations.

## Disable automatic reconnect

<CodeExample name="client/reconnect" />

## SDK details

<SdkNotes lang="csharp" />

`State` is one of `Disconnected`, `Connecting`, `Connected`, `Reconnecting`, and
`Disposed`. `StateChanged` reports transitions with the failure in `Reason`; `Error`
reports background failures.

- One instance owns one server session and supports concurrent callers. Use separate
  instances for separate accounts or endpoints.
- `ConnectAsync` joins one shared connection attempt. Caller cancellation stops only
  that caller's wait.
- Transport failures reconnect with exponential jitter up to 30 seconds. Sent
  requests fail unless a retry is configured. New requests wait for readiness.
- `ReconnectAsync` skips backoff or replaces an opening attempt. It keeps a ready socket.
- With `Reconnect = false`, only an explicit connect or a configured request retry
  can reopen a dropped socket.
- Server-rejected credentials, a failing token provider or socket callback, HTTP 401
  or 403 and strict protocol errors stop automatic retry.
- `CloseAsync` stops recovery and rejects waiters until the next `ConnectAsync`.
- `DisposeAsync` closes gracefully within `CloseTimeout`, then awaits cleanup.
  `Dispose` aborts immediately. Disposal is terminal and idempotent.

Event observers run off the socket and UI context; keep them short. Exceptions in
`Error` observers are contained. If an `Error` observer falls behind, at most
`NotificationQueueCapacity` errors wait and newer ones are dropped; `StateChanged`
events are never dropped.

<SdkNotes lang="go" />

Use `c.State()` for a snapshot and `OnStateChanged` or `OnError` for background events. `Disconnect(ctx)` stops the current connection cycle and keeps subscriptions. Call `Connect(ctx)` or `Reconnect(ctx)` to start a new one. `Reconnect` skips backoff and leaves a ready socket intact. `Close()` is final.

Dial's context controls setup. Each request accepts its own context.
The context bounds the full operation. `SendTimeout` covers the write queue
and write (30 s). `RequestTimeout` starts after the send (60 s). Canceling
a call during a write stops waiting and lets the write finish independently.
Sent calls fail on disconnect unless you explicitly configure [retries](timeouts.md).
Use `c.Done()` and `c.Err()` to detect the end of the current connection cycle. See
[options and defaults](https://github.com/Bobsans/DarkWS/blob/main/go/README.md).

HTTP 401/403 or an oversized incoming message stops recovery. Dial again after correcting the cause.

<SdkNotes lang="typescript" />

| Method | Behavior |
| --- | --- |
| `connect()` | Opens a socket; keeps an open or opening one |
| `reconnect()` | Resets backoff and connects now; keeps an open socket, replaces one still connecting |
| `close(code = 1000)` | Immediately rejects pending calls, closes, and stops reconnecting; `code` must be 1000 or 3000–4999 |
| `dispose()` | Terminal: stops timers, closes the socket, rejects pending requests |
| `send(data, jsonify = true)` | Sends raw data without waiting for a reply |

State getters: `connected`, `closing`, `closed`, `pendingRequestCount`.

- After an unexpected close the client reconnects with exponential backoff and
  jitter, starting from `reconnectTimeout` (1 s) and capped at 30 s.
- With `reconnect: false`, call `connectAsync()` after a drop. An in-flight request may still retry if explicitly configured.
- After an explicit `close()`, call `connect()` before using the client again.
- To replace an open socket, call `close()` and then `connect()`.
- `reconnectOnVisible: true` retries a pending reconnect as soon as the tab becomes
  visible instead of waiting out the backoff.

`close()` rejects requests and queued authentication/logout commands with
`ConnectionClosedError` before the native closing handshake finishes. The `sent`
flag still reports whether a request was sent; retries stop even if you reconnect
immediately. The native `close` event can arrive later.

**Heartbeat**

The client sends text `ping` after `pingInterval` (30 s) without activity. Every
successfully sent message and every incoming message restarts this interval,
including authentication messages and `pong`. After a ping, only a text `pong`
satisfies the heartbeat by default. If none arrives within `pongTimeout` (30 s),
the client drops the connection. Set `requirePong: false` to accept any inbound
frame as proof of liveness, or `pongTimeout: 0` to disable the deadline.

**Connection gates**

- `canConnect()` is checked before each attempt; while it returns false the client
  retries every 100 ms. Use it to wait for a condition such as being online.
- `beforeConnect()` is awaited before each attempt, for example to refresh a token.
  A rejection schedules a reconnect.

<SdkNotes end />
