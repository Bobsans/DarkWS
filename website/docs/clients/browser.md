---
sidebar_position: 1
title: Browser client
---

# Browser client

`darkws` is a dependency-free ESM client with TypeScript declarations.

```bash
npm install darkws
```

```ts
import DarkWs, { ErrorResponse } from "darkws";

// One client for the whole application, created and connected on first use.
export const client = DarkWs.lazy(() => ({
  secure: location.protocol === "https:",
  path: "/ws",
  authenticationToken: () => auth.accessToken(),
  // Reads are safe to repeat after a dropped connection; other actions fail at once.
  requestOptions: action => action.endsWith(":get") ? { retry: { connectionClosed: 3 } } : undefined,
}));

const user = await client.request<User>("user:get", { id: "42" });

const unsubscribe = client.onAction<User>("user:updated", updated => render(updated));

unsubscribe();
```

Start here rather than with a wrapper of your own: [`DarkWs.lazy()`](#application-wide-client)
is the application-wide singleton, and [`requestOptions`](#default-options-per-action)
sets timeouts and retries per action in one place.

`new DarkWs(options)` creates a client directly. Construction starts no socket and no
timer. `connect()` opens the socket; requests made before it opens wait for the
connection.

## Requests

```ts
const result = await client.request<Result, Input>("handler:action", input);
```

- The promise resolves with the response `data`.
- An error response rejects with `ErrorResponse`: `message` is the error code, `data`
  the optional details, and `request` the sent request.
- A lost connection rejects with `ConnectionClosedError`, a missing reply with
  `RequestTimeoutError`.

```ts
try {
  await client.request("message:delete", { id });
} catch (error) {
  if (error instanceof ErrorResponse && error.message === "message:forbidden") {
    showForbidden();
  } else {
    throw error;
  }
}
```

A string `error` field, including an empty string, signals a server error.
By default, malformed JSON, invalid envelopes and non-string errors stop the
connection and emit `clientError`. Set `strictProtocol: false` to ignore invalid
text messages and reject only the affected request for a non-string error.
The client does not validate the application-specific shape of `data`.

### Cancellation and ordered callbacks

```ts
const controller = new AbortController();
const item = await client.request<Item>("item:read", { id: 42 }, {
  signal: controller.signal, requireData: true,
  timeout: 5000, retry: { connectionClosed: 1, timeout: 1, jitter: 250 },
});
const off = client.onActionAsync<Item>("item:changed", async (item, signal) => {
  await updateView(item, signal);
});
```

Call `controller.abort()` to stop waiting during connection, sending, reply or
retry delay. This cannot undo work already accepted by the server.
`requireData` rejects missing response data and accepts explicit null.
`connectAsync(signal)`, `authenticate(token, signal)`, `logout(signal)` and
`send(data, jsonify, signal)` also support cancellation. Cancelling a sent
authentication command discards its socket because replies have no id.

`onActionAsync` runs callbacks in order and lets them await requests. On disconnect
the signal aborts and queued broadcasts are discarded. Callback failures emit
`clientError`. Queue overflow and oversized messages stop the client until
explicit reconnect. The browser has already assembled the message at this point.

### Timeouts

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

```ts
await client.request("report:build", input, 60000);
await client.request("report:build", input, { timeout: 60000 });
```

### Retries

Retries are off by default. Enable them **only for idempotent actions**, typically
reads: a timeout or disconnect can happen after the server already ran the action.

```ts
const user = await client.request<User>("user:get", { id: "42" }, {
  timeout: 5000,
  retry: { connectionClosed: 2, timeout: 1, jitter: 250 },
});
```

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

### Default options per action

`requestOptions` supplies defaults by action name:

```ts
const READ = { timeout: 45000, retry: { connectionClosed: 3, timeout: 1, jitter: 2000 } };

const client = new DarkWs({
  secure: true,
  path: "/ws",
  requestOptions: action => action.endsWith(":get") || action.endsWith(":list") ? READ : undefined,
});
```

Explicit options override the defaults field by field (`timeout`,
`retry.connectionClosed`, `retry.timeout`, `retry.jitter`). A numeric third argument
overrides only `timeout`. If the provider throws, the request rejects before sending.
`authenticate()` and `logout()` do not use it.

### Pending request limit

`maxPendingRequests` (256) bounds pending `request()`, `authenticate()`, and
`logout()` calls together, including connection waits and retry delays. One call
keeps one slot until it settles; retries reuse it. An excess call rejects at once
with `RangeError` and sends nothing. Raise the limit if the application needs more
concurrency. `pendingRequestCount` reports current usage.

Automatic session restoration is exempt, so a full queue can still authenticate.
Raw `send()` calls are not counted.

## Broadcasts and events

Subscribe to one broadcast action:

```ts
const off = client.onAction<Message>("message:created", message => append(message));
off(); // idempotent
```

The callback receives `data` directly (`undefined` when omitted, `null` when sent as
null). The type argument is not validated at runtime. Action names are case-sensitive.
Subscriptions survive reconnects.

`on(event, listener)` subscribes to client events and returns an unsubscribe function;
`off(event, listener)` also removes it:

| Event | Arguments | When |
| --- | --- | --- |
| `open` | `Event` | The socket is ready, after automatic authentication if configured |
| `sessionRestoreFailed` | `Error`, `Event` | Automatic authentication failed |
| `clientError` | `Error` | Async subscriber, broadcast conversion, protocol or limit failure |
| `close` | `CloseEvent` | A socket closed |
| `error` | `Event` | A socket error |
| `message` | `unknown`, `MessageEvent` | Any broadcast, as the full `{ id: "@", action, data }` envelope |
| `send` | `unknown` | Data was sent; for commands, local metadata without the token |

Use `client.isCurrentSocket(event)` in `open` and `close` listeners to ignore events
from a socket that has already been replaced. It returns false for every event after
disposal:

```ts
client.on("close", event => {
  if (!client.isCurrentSocket(event)) return;
  showOffline(event.code);
});
```

## Authentication

Messages from a replaced socket, or after `close()` / `dispose()`, are ignored.
Late replies cannot confirm commands on the new connection, and stale broadcasts
do not reach `message` or `onAction` subscribers.

### Manual

```ts
await client.authenticate(token); // sends auth:<token>, waits for auth:success
await client.logout();            // sends logout, waits for logout:success
```

- `auth:failed` rejects with `ErrorResponse`.
- `authenticate("")` rejects with `TypeError` without connecting; use `logout()`.
- Commands run one at a time. `controlTimeout` (30 s, `0` disables it) bounds each
  reply after it is sent. A timeout rejects with `RequestTimeoutError`, closes the
  socket, and rejects queued commands with `ConnectionClosedError`, so a late reply
  cannot confirm the wrong command.
- The client does not keep the token. After a reconnect the server session is gone
  unless you restore it.

### Automatic on every socket

`authenticationToken` is called whenever a socket opens:

```ts
const client = new DarkWs({
  secure: true,
  path: "/ws",
  authenticationToken: () => tokenStore.current(),
});
```

Once `logout()` acquires a request slot it disables the token provider, even if
the acknowledgement is lost. A subsequent successful `authenticate(token)`
enables it again. Keep the provider's source current and clear credentials
in cookies and URLs separately.

With a token provider, the client sends `auth:<token>` and holds requests until
`auth:success`. The `open` event then signals readiness. The `connected` getter
only reports the underlying socket state.

By default, missing credentials, a provider exception or `auth:failed` reject
waiting calls, emit `sessionRestoreFailed` and close the socket without `open`.
This applies on the first connection and after a reconnect. Correct the token
source and call `connect()` to try again.

Set `requireAuthentication: false` to allow anonymous use. A missing token then
skips authentication. A provider exception or rejection still fails waiting calls
and emits `sessionRestoreFailed`, but subsequent calls can use the open socket.
Without a provider, the client skips automatic authentication.

### Tokens in the URL

`query` adds parameters to the socket URL, and the server passes `token` to its
authenticator on upgrade:

```ts
new DarkWs({ secure: true, path: "/ws", query: () => ({ token: ticket() }) });
```

URLs end up in proxy and access logs. Prefer a short-lived ticket, or leave the URL
clean and use `authenticationToken`. After logout, clear whatever source `query` or
`authenticationToken` read, so a reconnect cannot restore old credentials.

## Connection lifecycle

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
- With `reconnect: false` there is no background retry, but the next request or
  `send()` opens a new socket.
- After an explicit `close()`, call `connect()` before using the client again.
- To replace an open socket, call `close()` and then `connect()`.
- `reconnectOnVisible: true` retries a pending reconnect as soon as the tab becomes
  visible instead of waiting out the backoff.

`close()` rejects requests and queued authentication/logout commands with
`ConnectionClosedError` before the native closing handshake finishes. The `sent`
flag still reports whether a request was sent; retries stop even if you reconnect
immediately. The native `close` event can arrive later.

### Heartbeat

The client sends text `ping` after `pingInterval` (30 s) without activity. Every
successfully sent message and every incoming message restarts this interval,
including authentication messages and `pong`. After a ping, only a text `pong`
satisfies the heartbeat by default. If none arrives within `pongTimeout` (30 s),
the client drops the connection. Set `requirePong: false` to accept any inbound
frame as proof of liveness, or `pongTimeout: 0` to disable the deadline.

### Connection gates

- `canConnect()` is checked before each attempt; while it returns false the client
  retries every 100 ms. Use it to wait for a condition such as being online.
- `beforeConnect()` is awaited before each attempt, for example to refresh a token.
  A rejection schedules a reconnect.

## Options

Omitted options and explicit `undefined` use the same defaults. Timer values must
be finite and between 0 and 2147483647 ms; `pingInterval` (or `pingTimeout`) must be
greater than 0. Zero disables the request, send, control, and PONG deadlines;
`reconnect: false` disables automatic reconnect. Zero connection-wait and reconnect
delays mean an immediate deadline or retry, respectively.

| Option | Default | Meaning |
| --- | --- | --- |
| `secure` | required | `wss` when true, `ws` when false |
| `path` | required | Endpoint path, such as `/ws` |
| `host` | `location.host` | Host and port |
| `query` | none | Object or function returning URL query parameters |
| `authenticationToken` | none | Token provider for automatic authentication |
| `requireAuthentication` | `true` with a provider | Stop on automatic restoration failure or a missing provider token |
| `strictProtocol` | `true` | Stop on invalid envelopes, binary messages or malformed JSON |
| `requirePong` | `true` | Require an explicit heartbeat reply |
| `maxMessageSizeBytes` | 1048576 | Maximum incoming UTF-8 bytes, zero disables the limit |
| `notificationQueueCapacity` | 256 | Waiting broadcasts for async handlers |
| `encodeData` / `decodeData` | none | Convert outgoing JSON data and incoming success or broadcast data, leaving protocol fields alone |
| `sendTimeout` | 30000 | Wait for the browser send buffer to drain before writing. Zero disables the wait |
| `closeTimeout` | 5000 | Maximum wait for the close event in `closeAsync` |
| `requestTimeout` | 60000 | Reply deadline in ms; `0` disables it |
| `requestOptions` | none | Default request options per action |
| `maxPendingRequests` | 256 | Pending request and command limit |
| `controlTimeout` | 30000 | Reply deadline for `authenticate()` and `logout()`; `0` disables it |
| `waitConnectionTimeout` | 30000 | Wait for an open socket, in ms |
| `reconnect` | `true` | Reconnect in the background after a drop |
| `reconnectTimeout` | 1000 | Base reconnect delay in ms |
| `reconnectOnVisible` | `false` | Skip backoff when the tab becomes visible |
| `pingInterval` | 30000 | Idle time before a heartbeat in ms (`pingTimeout` is a deprecated alias) |
| `pongTimeout` | 30000 | Heartbeat reply deadline in ms; `0` disables it |
| `canConnect` | none | Gate checked before connecting |
| `beforeConnect` | none | Async hook awaited before connecting |
| `debug` | `false` | Log sent and invalid messages to the console |

Request ids use `crypto.randomUUID()` when available and `crypto.getRandomValues()`
otherwise, so plain `http:` pages work too.

## Application-wide client

`DarkWs.lazy()` returns a `LazyDarkWs` facade that creates the client on first use.
Options can be a function, read when the client is created:

```ts
export const dws = DarkWs.lazy(() => ({
  secure: config.apiUrl.protocol === "https:",
  host: config.apiUrl.host,
  path: "/ws",
  authenticationToken: () => session.token,
}));

const user = await dws.request<User>("user:get", { id: "42" });
dws.onAction<User>("user:updated", render);
```

- Nothing is created by `lazy()` itself. The first `request()`, `send()`,
  `authenticate()`, `logout()`, `on()`, `onAction()`, or `reconnect()` creates the
  client and connects it. Subscribing connects too, so broadcasts arrive at once.
- `instance` returns the underlying client, created without connecting, for state
  such as `connected`.
- `close(code)` closes the client; the next use connects again. Close through the
  facade, not through `instance.close()`.
- The facade keeps its own subscriptions. `reset()` disposes the client, rejecting its
  pending requests, and re-reads the options. Subscriptions move to the new client,
  which connects at once if the previous one was started. Use it after switching
  user or server.
- `reset(true)` also drops all subscriptions and leaves the facade idle, which is
  useful between tests.

## Comparison with the .NET client

Both clients share the protocol but differ in a few lifecycle policies. See
[Protocol](../protocol.md#client-lifecycle-contract).
