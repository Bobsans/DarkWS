---
sidebar_position: 5
title: WebSocket
---

# WebSocket

**WebSocket protocol 1.0** defines the shared baseline. Clients and servers
can upgrade in either order within a protocol major. Use only features both
peers support. No version exchange is required on connection.
See the [wire specification](https://github.com/Bobsans/DarkWS/blob/main/protocol/websocket.md)
and [compatibility policy](https://github.com/Bobsans/DarkWS/blob/main/protocol/compatibility.md).

## Transport

- A WebSocket upgrade to the path passed to `MapDarkWs` or the Go HTTP router. Browsers send an `Origin`
  header that the server may check against `AllowedOrigins`.
- An optional query parameter (`token` by default) is passed to the server's
  authenticator.
- **Use UTF-8 text messages.** The Go server and .NET client close on binary frames with status 1003. The ASP.NET Core server may treat binary input as text.
- Messages larger than the server's `MaxMessageSizeBytes` (1 MiB) close the
  connection with 1009.

## JSON messages

| Direction | Shape |
| --- | --- |
| Request | `{ "id": string, "action": string, "data"?: unknown }` |
| Success | `{ "id": string, "data"?: unknown }` |
| Error | `{ "id": string, "error": string, "data"?: unknown }` |
| Broadcast | `{ "id": "@", "action": string, "data"?: unknown }` |

```text
→ { "id": "7f3c", "action": "math:sum", "data": { "left": 2, "right": 3 } }
← { "id": "7f3c", "data": { "value": 5 } }

→ { "id": "7f3d", "action": "message:delete", "data": { "id": "42" } }
← { "id": "7f3d", "error": "message:forbidden" }

← { "id": "@", "action": "message:created", "data": { "text": "hi" } }
```

- The client chooses request ids. They must be non-empty and must not be `@` or
  `@auth`; a request with a reserved id is rejected without running its action.
- Responses carry the request's id and may arrive in any order.
- A response is an error whenever it has an `error` field.
- `data` is omitted only when the server used an overload without data (`Ok()`,
  `PublishAsync(target, action)`). Overloads with data always write it, as `null` for
  a null value.
- Envelope names are fixed as `id`, `action`, `data`, and `error` by
  `JsonPropertyName` attributes. `JsonOptions` naming policies apply to application
  DTO properties inside `data` (camelCase by default), not to those envelope names.
- The `invalid-request` reply to a request with a reserved id uses an empty id, so it
  cannot be mistaken for a broadcast or a legacy control reply.

## Text commands

System commands and their replies are plain text, without JSON or ids:

| Command | Success | Failure |
| --- | --- | --- |
| `auth:<token>` | `auth:success` | `auth:failed` |
| `logout` | `logout:success` | The connection fails if logout cannot complete |
| `ping` | `pong` | None |

Because replies have no id, clients must send at most one `auth:`/`logout` at a
time and wait for its reply. If a reply does not arrive in time, the client should
close the socket, so that a late reply cannot be read as the answer to the next
command. Commands are processed in order with requests on the same connection.

Send `ping` regularly; each server closes connections that are silent for
`ReceiveIdleTimeout` (2 minutes). A missing `pong` tells the client the connection
is dead.

## Error codes

| Code | Meaning |
| --- | --- |
| `darkws:error:invalid-action` | No such action |
| `darkws:error:invalid-request` | Malformed JSON, missing or invalid fields, or a payload that cannot be bound |
| `darkws:error:authorization-required` | The action requires a session |
| `darkws:error:request-failed` | The handler failed unexpectedly |
| `darkws:error:busy` | The connection's request queue stayed full |
| `auth:failed` | Text reply to a rejected `auth:` command |

Servers can rename the `darkws:error:*` codes through `DarkWsOptions`. Every other
code comes from the application.

## Close and HTTP status codes

| Code | Sent by | Cause |
| --- | --- | --- |
| HTTP 400 | Server | Not a WebSocket request |
| HTTP 401 | Server | The upgrade authenticator threw |
| HTTP 403 | Server | The `Origin` is not allowed |
| 1000 | Either | Normal closure |
| 1003 | .NET client | The server sent a binary frame |
| 1008 | Server | An `auth:`/`logout` arrived when the command queue was full |
| 1009 | Either | A message exceeded the size limit |

## Client lifecycle contract

See [reconnection](clients/reconnection.md) and [timeouts](clients/timeouts.md) for all SDKs.

All three SDKs follow the same [client transcript](https://github.com/Bobsans/DarkWS/blob/main/protocol/test-vectors/clients.json).

- An initial transport failure and a later disconnect use the same backoff. The first delay is 0.5–1 s and the ceiling doubles up to 30 s. Disabling reconnect requires an explicit connection after a drop. Only an already pending operation with a configured retry may reopen the socket.
- The client ignores broadcasts during automatic login. A missing token or failed login stops recovery by default. In optional mode a missing token skips login. A provider error or rejection fails waiting calls and permits subsequent calls on the open socket. Logout suppresses the provider until a successful manual login. Clear application credentials separately.
- Each buffered subscription preserves its own order and has space for 256 waiting messages. Overflow removes only that subscription. Subscribe again and refresh state after a gap. There is no replay.
- The incoming limit is 1 MiB. Up to 256 requests and manual commands may be pending. Reply deadlines start after sending. Requests get 60 s and session commands get 30 s. Connection and send deadlines are 30 s each. Close waits up to 5 s. Browser send and close limits bound local waits.
- After 30 s idle a heartbeat requires a text pong within 30 s. Strict message validation is on by default. Compatibility mode ignores malformed text and rejects a correlated reply with an invalid error field. Size limits still apply.
- A disconnect error's `Sent` or `sent` flag means at least one attempt may have reached the server. Retry only idempotent actions. Retrying requests is opt-in.

### Matching policies

| C# | TypeScript | Go |
| --- | --- | --- |
| `RequestAsync<T>` | `request<T>` + `requireData: true` | `Request[T]` |
| `RequestAsync` | `request` | `Call` |
| `SendActionAsync` | `sendAction` | `SendAction` |
| `SendAsync` | `send` | `Send`, `SendText` |
| `ConnectAsync`, `ReconnectAsync` | `connectAsync`, `reconnect` | `Connect`, `Reconnect` |
| `CloseAsync`, `DisposeAsync` | `closeAsync`, `dispose` | `Disconnect`, `Close` |
| `OnAsync<T>` | `onActionAsync<T>` | `Subscribe[T]` |
| `OnMessage`, `OnSend` | `message`, `send` | `OnMessage`, `OnSend` |
| `StateChanged`, `Stats()`, `Logger` | `stateChanged`, `stats()`, `logger` | `OnStateChanged`, `Stats()`, `Logger` |
| `AllowAnonymous = true` | `requireAuthentication: false` | `AllowAnonymous: true` |
| `DisableHeartbeat = true` | `disableHeartbeat: true` | `DisableHeartbeat: true` |
| `RequirePong = false` | `requirePong: false` | `AnyMessagePong: true` |
| `StrictProtocol = false` | `strictProtocol: false` | `LenientProtocol: true` |
| `CancellationToken` | `AbortSignal` | `context.Context` |

Statistics include the current state, pending calls, active subscriptions and cumulative counts for connections, attempts, reconnects, requests, errors, retries, response timeouts, broadcasts and queue overflows. A logical request counts once, before typed result decoding. Diagnostic loggers receive categories without credentials or payloads. Application traffic observers can see data, so keep them short and avoid logging sensitive values.
