---
title: Authentication
---

# Authentication

Authenticate after connecting, or configure a provider to restore the session on every new socket. A manual login does not save the token. Clear any HTTP cookies, headers and URL credentials separately on logout.

All SDKs ignore broadcasts during automatic login. Manual control deadlines start after writing the command. Use `AllowAnonymous` in C# and Go or `requireAuthentication: false` in TypeScript only if anonymous access is safe. Missing credentials then skip login. Provider errors and rejected tokens fail waiting operations before later calls can use the socket. In Go, use `New` and `Connect` to keep that client after a rejected initial login. `Dial` closes its client on any setup error.

## Manual login and logout

<CodeExample name="client/login" />

## Restore the session

<CodeExample name="client/provider" />

## SDK details

<SdkNotes lang="csharp" />

- `AuthenticateAsync` sends `auth:<token>` and waits for `auth:success`. Rejection
  throws `DarkWsResponseException` with code `auth:failed`, action `auth`, and an
  empty request id.
- `LogoutAsync` sends `logout` and waits for `logout:success`.
- Commands run one at a time. A timeout or cancellation while a command is in flight
  discards the socket, so a late reply cannot complete a later command. A command
  cancelled while still queued was never sent and leaves the socket in use.
- Manual authentication does not keep the token for reconnect.

The provider returns `ValueTask<string?>` and runs for every fresh socket. Requests
wait until authentication succeeds. By default, with a configured provider, a missing token,
a provider exception, or `auth:failed` is a permanent readiness failure: the state
becomes `Disconnected` with the reason, and automatic retries stop. Fix the cause and
call `ConnectAsync`.

Malformed, binary, or oversized messages received while the token provider is
pending also fail readiness immediately with `DarkWsProtocolException`. The
provider is canceled, the protocol close status is preserved, and automatic
reconnect stops; ordinary transport failures remain retryable.

Starting `LogoutAsync` disables the provider, even if the acknowledgement is lost.
A logout rejected by `MaxPendingRequests` has not started and leaves it enabled.
Only an `AuthenticateAsync` invoked after that logout can re-enable it on success;
earlier calls, including queued authentication commands, cannot undo the logout.

**HTTP-level credentials**

`ConfigureWebSocketOptionsAsync` runs before every upgrade and can set headers,
cookies, certificates, or a proxy:

<CodeExample name="client/http-credentials" />

Use it when the HTTP endpoint requires authentication before the socket opens. HTTP
identity and the DarkWS session are separate: clear application-owned headers and
cookies on logout so a reconnect cannot restore the old identity.

Provider and configuration callbacks must honor cancellation and must not call the
client whose connection they are preparing.

<SdkNotes lang="go" />

Pass `&client.Options{Token: loadToken}` to Dial. The token provider has the
signature `func(context.Context) (string, error)`. The client waits for the
server to acknowledge the token before sending queued calls. A rejected token
ends automatic recovery by default. For manual sessions use `c.Authenticate(ctx, token)`
and `c.Logout(ctx)`. Once admitted, logout suspends the provider even if the
acknowledgement is lost. A successful manual login enables it again. Manage
URL credentials and cookies separately. HTTP 401/403 and an oversized
incoming message stop automatic reconnect.

<SdkNotes lang="typescript" />

Messages from a replaced socket, or after `close()` / `dispose()`, are ignored.
Late replies cannot confirm commands on the new connection, and stale broadcasts
do not reach `message` or `onAction` subscribers.

- `auth:failed` rejects with `ErrorResponse`.
- `authenticate("")` rejects with `TypeError` without connecting; use `logout()`.
- Commands run one at a time. `controlTimeout` (30 s, `0` disables it) bounds each
  reply after it is sent. A timeout rejects with `RequestTimeoutError`, closes the
  socket, and rejects queued commands with `ConnectionClosedError`, so a late reply
  cannot confirm the wrong command.
- The client does not keep the token. After a reconnect the server session is gone
  unless you restore it.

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

**Tokens in the URL**

`query` adds parameters to the socket URL, and the server passes `token` to its
authenticator on upgrade:

<CodeExample name="client/url" />

URLs end up in proxy and access logs. Prefer a short-lived ticket, or leave the URL
clean and use `authenticationToken`. After logout, clear whatever source `query` or
`authenticationToken` read, so a reconnect cannot restore old credentials.

<SdkNotes end />
