---
title: Requests
---

# Requests

A request has a name, optional data and a unique ID assigned by the client. A successful response may omit `data`. Choose the call that matches the server contract.

## Read a typed response

<CodeExample name="client/sum" />

See [the full program](../getting-started.md) for the `SumResult` type and connection setup. TypeScript type parameters do not validate incoming JSON.

## Wait for acknowledgement

<CodeExample name="client/ack" />

Omit the payload to leave out `data`. Use an explicit null value to send JSON `null`. The server can still [reject the request](errors.md) even when no response data is expected.

## Send without waiting for a reply

Use `await client.SendActionAsync("audit:seen", data)`, `await client.sendAction("audit:seen", data)` or `c.SendAction(ctx, "audit:seen", data)`. The SDK generates a fresh ID. Omit the argument to omit `data`. An explicit null is preserved. These writes use no pending slot and never retry. Successful completion confirms local sending only. Use a request when you need to detect a server rejection.

## Payload rules

<SdkNotes lang="csharp" />

| Call | Sends | Returns |
| --- | --- | --- |
| `RequestAsync<T>(action, ct)` | No `data` | Deserialized `data` |
| `RequestAsync<T>(action, payload, ct)` | `payload` as `data` | Deserialized `data` |
| `RequestAsync(action, ct)` | No `data` | Completes on acknowledgement |
| `RequestAsync(action, payload, ct)` | `payload` as `data` | Completes on acknowledgement |

- Actions without a result still wait for acknowledgement and throw on server errors.
- `(object?)null` sends explicit JSON null; omitting the payload omits `data`.
- Typed requests require a `data` field in the response. The DarkWS server always
  writes it for data results; JSON null becomes `default`.
- Nullable annotations are not enforced at runtime; JSON null follows System.Text.Json
  rules.
- Use `JsonElement` for dynamic results. Returned elements stay valid after receive
  buffers are released.

<SdkNotes lang="go" />

For an action with no result, use `_, err := c.Call(ctx, "todo:clear")`.
Omit the payload to leave out `data`, or pass `nil` for JSON null.
`client.Request[T]` returns `client.ErrNoData` when the result is absent.
For nullable results use a pointer such as `*int`. An explicit null for
`int` returns a decoding error.
Use `errors.As` with `*client.ResponseError` to access the error code and raw JSON details.

<SdkNotes lang="typescript" />

`client.request<Result, Input>(action, input)` resolves to the response data. Set `requireData: true` to reject a missing field while accepting explicit null.

<SdkNotes end />

## Cancellation

Cancel the local wait with a token, a context deadline or an abort signal. The server may already have executed the request. Configure [timeouts and retries](timeouts.md) separately.

<CodeExample name="client/cancel" />
