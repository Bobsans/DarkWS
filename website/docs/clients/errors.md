---
title: Error handling
---

# Error handling

Handle domain errors by their public code. Propagate unexpected failures and distinguish them from [transport loss](reconnection.md).

<CodeExample name="client/error" />

## SDK details

<SdkNotes lang="csharp" />

`DarkWsResponseException` exposes `Code`, `Action`, `RequestId`, and optional `ErrorData` (`JsonElement?`).

Cancelling a request or timing out does not undo server work. Once a write has
started, caller cancellation does not cancel the shared socket.

| Exception | Meaning |
| --- | --- |
| `DarkWsResponseException` | The server replied with an error |
| `DarkWsTimeoutException` | `Stage` is `Connection`, `Send`, or `Response` |
| `DarkWsConnectionException` | Connection failed or closed; `CloseStatus`, `CloseReason` |
| `DarkWsProtocolException` | The server violated the protocol; `CloseStatus` |
| `DarkWsClientLimitException` | `MaxPendingRequests` reached; nothing was sent |
| `JsonException` | A payload or result could not be converted |

Transport failure messages name the cause chain by exception type and error code (for
example `SocketError.ConnectionRefused`), never by its text, which could contain the
endpoint's query token.

<SdkNotes lang="go" />

`*client.TimeoutError` identifies the stage in `Stage`. `*client.ConnectionError` carries `HTTPStatus`, `CloseStatus` and `CloseReason`. `ResponseError` also includes the action and request ID.

Use `errors.As` for `*client.ResponseError` with `Code` and raw JSON `Data`. Use `errors.Is` for `client.ErrBusy` (pending limit), `client.ErrDisconnected` (transport loss), `client.ErrProtocol` (invalid frame) and `context.DeadlineExceeded` (deadline). `client.ErrNoData` indicates a missing typed result.

<SdkNotes lang="typescript" />

- The promise resolves with the response `data`.
- An error response rejects with `ErrorResponse`: `message` is the error code, `data`
  the optional details, and `request` the sent request.
- A lost connection rejects with `ConnectionClosedError`, a missing reply with
  `RequestTimeoutError`.

A string `error` field, including an empty string, signals a server error.
By default, malformed JSON, invalid envelopes and non-string errors stop the
connection and emit `clientError`. Set `strictProtocol: false` to ignore invalid
text messages and reject only the affected request for a non-string error.
The client does not validate the application-specific shape of `data`.

See [protocol error codes](../protocol.md#error-codes).

<SdkNotes end />
