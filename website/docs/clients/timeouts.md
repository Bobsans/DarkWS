---
title: Timeouts and retries
---

# Timeouts and retries

The default connection and send deadlines are 30 seconds each. The 60-second reply timeout begins after sending. Bound the total wait separately. An interrupted write or a missing reply does not tell you whether the server ran the action.

To remove a request, control, send or pong deadline, use `Timeout.InfiniteTimeSpan` in C#, `client.NoTimeout` in Go or `0` in TypeScript. With no pong deadline, idle pings continue. Use `DisableHeartbeat` or `disableHeartbeat` to stop pings entirely. To remove the SDK message size cap, use `-1` in C# and Go or `0` in TypeScript. Platform limits still apply. Keep the 1 MiB default unless you have another bound on memory usage.

## Set a deadline for a read

Retries are opt-in. Repeat only idempotent operations. The examples allow retries for `item:read`.

<CodeExample name="client/retry" />

## SDK details

<SdkNotes lang="csharp" />

`RequestOptions` runs once per application call, including ordinary `RequestAsync`.
Each non-null per-call setting overrides the corresponding action default. Each
attempt gets a fresh id and reply deadline. All attempts occupy one slot in
`PendingRequestCount`. Use a cancellation token to bound the entire operation.

Both retry budgets default to zero. Only retry **idempotent actions**. The server
may already have completed a timed-out request. `ConnectionClosedRetries` covers
disconnects and connection wait timeouts. `TimeoutRetries` covers reply timeouts.
`RetryJitter` sets the maximum random delay before each retry. A server rejection,
explicit close, permanent failure or cancellation ends the call.

`SendAsync(data, cancellationToken: ct)` writes JSON without awaiting a response.
Use `jsonify: false` for raw text. Use the dedicated authentication methods for
commands that require an acknowledgement. Raw sends and controls never retry.

<SdkNotes lang="go" />

The client evaluates `Options.RequestOptions` once per call by action name.
Nonzero fields in `CallWithOptions` and `RequestWithOptions[T]` override those
defaults. Use `DisableRetries: true` to clear both budgets and
`Timeout: client.NoTimeout` to disable the SDK reply deadline. Bound the total
operation with a context.

`ConnectionClosedRetries` covers transport loss and connection wait timeouts.
`TimeoutRetries` covers reply timeouts. `RetryJitter` bounds a random pause
before each retry. Attempts have distinct IDs and reply deadlines but share one
pending slot. Explicit disconnect, cancellation and server rejection end retries.
A connection retry can open a socket even with `DisableReconnect`.

Use `c.SendAction(ctx, action, data)` to ignore the reply, `c.Send(ctx, value)`
for JSON or `c.SendText(ctx, text)` for plain text. These writes never retry.
Success only confirms a socket write. Use `Authenticate` and `Logout` for session commands.

`ConnectTimeout`, `SendTimeout` and `RequestTimeout` apply to separate stages. A parent context can expire first. Zero values select SDK defaults. A `ControlTimeout` after sending login or logout discards the socket.

<SdkNotes lang="typescript" />

For the example above, call `controller.abort()` to stop waiting during connection, sending, reply or
retry delay. This cannot undo work already accepted by the server.
`requireData` rejects missing response data and accepts explicit null.
`connectAsync(signal)`, `authenticate(token, signal)`, `logout(signal)` and
`send(data, jsonify, signal)` also support cancellation. Cancelling a sent
authentication command discards its socket because replies have no id.

**Timeouts**

Each attempt has separate deadlines.

- `waitConnectionTimeout` (30 s) bounds waiting for an open socket.
- `sendTimeout` (30 s) bounds waiting for earlier buffered writes to drain.
- `requestTimeout` (60 s) bounds waiting for the reply and starts after sending.
  Raise it per action through `requestOptions` for actions that legitimately take longer.

A retry starts new deadlines. `requestTimeout: 0` disables reply expiry.
`closeAsync(code)` waits up to `closeTimeout` for the native close event.
A send queue or close timeout raises a `TimeoutError` DOMException. Browser
WebSockets cannot confirm delivery or forcibly terminate a closing socket.

Override the reply timeout per call with a number or an options object:

<CodeExample name="client/timeout" />

**Retries**

Retries are off by default. Enable them **only for idempotent actions**, typically
reads: a timeout or disconnect can happen after the server already ran the action.

<CodeExample name="client/retry-browser" />

- `connectionClosed` and `timeout` are the number of **additional** attempts after
  `ConnectionClosedError` and `RequestTimeoutError`.
- `jitter` adds a random delay of up to that many milliseconds before each retry.
- Each attempt gets a fresh request id; a late reply to an earlier attempt is ignored.
- Server error replies are never retried, and neither are authentication commands.
- Retries may open a connection even with `reconnect: false`. `close()` and
  `dispose()` cancel them.
- Counts must be non-negative safe integers and `timeout` and jitter within
  0–2147483647 ms, or the call rejects with `RangeError` before connecting.

`ConnectionClosedError.sent` is true if any attempt reached `WebSocket.send()`. It
does not prove the server ran the action; `false` means nothing was sent, so a retry
cannot run it twice.

**Default options per action**

`requestOptions` supplies defaults by action name:

<CodeExample name="client/defaults" />

Explicit options override the defaults field by field (`timeout`,
`retry.connectionClosed`, `retry.timeout`, `retry.jitter`). A numeric third argument
overrides only `timeout`. If the provider throws, the request rejects before sending.
`authenticate()` and `logout()` do not use it.

**Pending request limit**

`maxPendingRequests` (256) bounds pending `request()`, `authenticate()`, and
`logout()` calls together, including connection waits and retry delays. One call
keeps one slot until it settles; retries reuse it. An excess call rejects at once
with `RangeError` and sends nothing. Raise the limit if the application needs more
concurrency. `pendingRequestCount` reports current usage.

Automatic session restoration is exempt, so a full queue can still authenticate.
Raw `send()` calls are not counted.

<SdkNotes end />
