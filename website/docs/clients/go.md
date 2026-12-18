---
title: Go client
---

# Go client

Use Go 1.24 or newer. To try the client before its first release, place your
application beside the DarkWS checkout and run these commands next to your
application's `go.mod`.

<CodeExample name="install/client" />

After release, new applications can install the package with
`go get github.com/Bobsans/DarkWS/go/v5/client@latest`.

See [connections](connection.md), [requests](requests.md) and [subscriptions](subscriptions.md) for shared examples.

## Options

Pass a `*slog.Logger` in `Logger` for state transitions, retries and failure
categories. Logging is off by default. Read `c.Stats()` for current state,
pending calls, subscriptions, connection attempts, retries, reply timeouts,
notification overflows and background errors. Counters span connection cycles.

Zero values select these defaults. Use `DisableHeartbeat` and `DisableReconnect` to turn those features off.

| `client.Options` | Default |
| --- | --- |
| `ConnectTimeout`, `SendTimeout`, `ControlTimeout` | 30 s each |
| `CloseTimeout` | 5 s |
| `RequestTimeout` | 60 s after sending |
| `PingInterval`, `PongTimeout` | 30 s each |
| `ReconnectDelay` | 1 s initially |
| `MaxMessageBytes` | 1 MiB |
| `MaxPending` | 256 calls |
| `SubscriptionBuffer` | 256 per subscription |
| `AllowAnonymous`, `LenientProtocol`, `AnyMessagePong` | false |
| `OnMessage`, `OnSend` | nil |

Use `OnMessage` for all broadcasts and `OnSend` for action names and IDs. See the [common settings](../protocol.md#matching-policies).

## Connect and send a request

`client.New` validates settings without opening the connection. `Dial` also waits for readiness.

<CodeExample name="start/client" />

For an action with no result, use `_, err := c.Call(ctx, "todo:clear")`.
Omit the payload to leave out `data`, or pass `nil` for JSON null.
`client.Request[T]` returns `client.ErrNoData` when the result is absent.
For nullable results use a pointer such as `*int`. An explicit null for
`int` returns a decoding error.
Use `errors.As` with `*client.ResponseError` to access the error code and raw JSON details.

## Receive updates

<CodeExample name="client/subscribe" />

The client keeps subscriptions across reconnects. A full buffer terminates
only that subscription with `client.ErrSlowConsumer`. Reload application state
if updates might have been missed.

## Session and reconnects

Use `c.State()` for a snapshot and `OnStateChanged` or `OnError` for background events. `Disconnect(ctx)` stops the current connection cycle and keeps subscriptions. Call `Connect(ctx)` or `Reconnect(ctx)` to start a new one. `Reconnect` skips backoff and leaves a ready socket intact. `Close()` is final.

Pass `&client.Options{Token: loadToken}` to Dial. The token provider has the
signature `func(context.Context) (string, error)`. The client waits for the
server to acknowledge the token before sending queued calls. A rejected token
ends automatic recovery by default. For manual sessions use `c.Authenticate(ctx, token)`
and `c.Logout(ctx)`. Once admitted, logout suspends the provider even if the
acknowledgement is lost. A successful manual login enables it again. Manage
URL credentials and cookies separately. HTTP 401/403 and an oversized
incoming message stop automatic reconnect.

Dial's context controls setup. Each request accepts its own context.
The context bounds the full operation. `SendTimeout` covers the write queue
and write (30 s). `RequestTimeout` starts after the send (60 s). Canceling
a call during a write stops waiting and lets the write finish independently.
Sent calls fail on disconnect unless you explicitly configure [retries](timeouts.md).
Use `c.Done()` and `c.Err()` to detect the end of the current connection cycle. See
[options and defaults](https://github.com/Bobsans/DarkWS/blob/main/go/README.md).
