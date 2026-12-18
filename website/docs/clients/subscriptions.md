---
title: Subscriptions
---

# Subscriptions

Subscribe before the server publishes. Match the action name exactly. Keep the subscription for as long as you need events. All clients keep subscriptions across reconnects, but missed events are lost.

<CodeExample name="client/subscribe" />

## SDK details

<SdkNotes lang="csharp" />

- Dispose a subscription to remove it. Subscriptions survive reconnects.
- Each subscription delivers in order outside the socket reader. Different subscriptions can run concurrently and await requests on the same client.
- A callback already picked for invocation may still run after unsubscribe.
- Exceptions are reported through `Error` and do not stop delivery to others.
- Typed subscriptions require a `data` field; the server always writes it for
  broadcasts with data.

Callbacks do not capture a UI context. Post to it yourself:

<CodeExample name="client/ui" />

Each subscription has its own queue (`NotificationQueueCapacity`, 256). Overflow removes that subscription and reports `DarkWsClientLimitException` through `Error`. Subscribe again and refresh state. A disconnect discards queued events and cancels the running callback token.

<SdkNotes lang="go" />

`client.Subscribe[Message]` decodes payloads in order outside the socket reader.
Missing or incompatible data reports a `*client.NotificationError` through
`OnError` and skips only that event. Use `c.Subscribe(action)` for raw JSON
or notifications without data.

The Go example waits for a single event inside a function returning `error`. For continuous delivery read from `updates.C` in a loop and inspect `updates.Err()` when it closes.

The client keeps subscriptions across reconnects. A full buffer terminates
only that subscription with `client.ErrSlowConsumer`. Reload application state
if updates might have been missed.

<SdkNotes lang="typescript" />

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

<CodeExample name="client/socket-event" />

**Ordered delivery**

<CodeExample name="client/ordered" />

`onActionAsync` preserves order within each subscription. Disconnect aborts the signal and clears waiting events. Overflow removes only the slow subscription and emits `clientError` with a `RangeError`. Subscribe again after refreshing state. Oversized messages stop the client. `onAction` runs synchronously without a queue.

<SdkNotes end />
