---
title: Browser client
---

# Browser client

`darkws` is a dependency-free ESM client with TypeScript declarations.

See [Connection](connection.md), [Requests](requests.md), [Subscriptions](subscriptions.md), [Authentication](authentication.md), [Reconnection](reconnection.md) and [Timeouts](timeouts.md) for shared examples.

<CodeExample name="install/client" />

<CodeExample name="start/client" />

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
| `notificationQueueCapacity` | 256 | Waiting messages per async subscription |
| `disableHeartbeat` | `false` | Turn off ping and pong deadlines |
| `logger` | none | Receives an event name and diagnostic fields without application data |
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

Use `state` and `on("stateChanged", (state, previous) => …)` for session readiness. `connected` describes the underlying socket. `stats()` reports gauges and cumulative counters across reconnects.

## Application-wide client

`DarkWs.lazy()` returns a `LazyDarkWs` facade that creates the client on first use.
Options can be a function, read when the client is created:

<CodeExample name="browser/lazy" />

- Nothing is created by `lazy()` itself. The first `request()`, `send()`, `sendAction()`,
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
