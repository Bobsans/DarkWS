---
title: Authentication
---

# Authentication

A DarkWS session is an immutable object attached to a connection. It carries the
user, a session id used for [session broadcasts](broadcasts.md), and the groups the
connection belongs to. A connection without a session is anonymous and can call only
`[AllowAnonymous]` or `server.AllowAnonymous` actions.

A session is set in two places:

1. **On upgrade.** When the WebSocket opens, the authenticator receives the HTTP
   request and the `token` query parameter.
2. **By command.** The client sends the text command `auth:<token>` over the open
   socket to sign in or refresh credentials, and `logout` to sign out, without
   reconnecting.

## Validate credentials

Use the [session types](sessions.md) from the next page. Supply your own token validator. Return an empty session reference to allow anonymous access. In Go an error during upgrade rejects the request with HTTP 401.

<CodeExample name="server/authenticator" />

Register the authenticator once, before accepting requests.

<CodeExample name="server/register-auth" />

A duplicate `AddAuthenticator` throws `InvalidOperationException`. Without `Authenticate`, Go accepts anonymous connections only. A failed `auth:` clears the current session by default. See [client authentication](../clients/authentication.md) for restoring credentials.

## Default: the ASP.NET identity

Without configuration, DarkWS uses the ASP.NET Core identity of the upgrade request.
If `HttpContext.User` is authenticated (cookie, bearer, or any other scheme that runs
before `MapDarkWs`), the connection gets an `AspNetDarkWsSession` with that user and
no groups. Its id is the `sid` claim, else the ASP.NET session id, else a random id
that stays stable for the connection.

This default authenticator trusts only the HTTP identity. It does not validate
`auth:<token>` commands: while the user is authenticated, any token succeeds with the
same identity. Register your own authenticator to validate tokens.

## Authenticator lifetime

- The upgrade authenticator is resolved from the upgrade request's scope, which
  lives for the whole connection.
- Each `auth:` command resolves the authenticator from a new scope.

Resolve short-lived dependencies such as a `DbContext` through `IServiceScopeFactory`
if the authenticator is used at upgrade.

## Upgrade authentication

The upgrade reads the token from the `token` query parameter; change it with
`DarkWsOptions.AuthenticationQueryParameter`. The token is optional: without one,
your authenticator decides from the HTTP request alone.

| Authenticator result | Outcome |
| --- | --- |
| A session | Connection opens authenticated |
| `null` | Connection opens anonymous |
| Throws | Logged as an error; HTTP 401, no socket |

Set `AcceptAnonymousOnUpgradeAuthenticationException = true` to accept the socket
anonymously when the authenticator throws. Request and shutdown cancellation is never
treated as an authentication failure.

Tokens in URLs can reach proxy and access logs. Prefer a short-lived connection
ticket, or open the socket anonymously and authenticate with `auth:` (see
[Security](../security.md#tokens-in-urls)).

## Authentication commands

| Command | Success reply | Failure reply |
| --- | --- | --- |
| `auth:<token>` | `auth:success` | `auth:failed` |
| `logout` | `logout:success` | The connection fails if logout cannot complete |

- A successful `auth:` replaces the session. `logout` always clears it.
- By default a failed `auth:` (rejection, empty token, or exception) also clears the
  previous session. Set `KeepSessionOnFailedAuthentication = true` to keep the
  current session, principal, and group indexes; the reply is still `auth:failed`.
  Use it only when the host still enforces the retained session's expiry.
- Commands keep their order relative to requests on the connection.
- Already running actions are not rolled back by logout.

The [client SDKs](../clients/authentication.md) send these commands and can restore sessions after reconnecting.

## React to session changes

`DarkWsConnectionHooks.OnAuthenticatedAsync` runs after the session is replaced,
cleared by logout, or cleared by a failed `auth:`. It receives the previous session;
the current one may be null. It is not called when
`KeepSessionOnFailedAuthentication` keeps the session unchanged. See
[Filters and hooks](pipeline.md#connection-hooks).

## Changing groups {#changing-groups}

See [session membership](sessions.md) for details.

## Responsibilities of the application

DarkWS does not validate, expire, or revoke tokens:

- Token expiry or revocation does not close an existing connection. Enforce session
  lifetime and ongoing authorization in the application, for example by closing
  connections from a revocation handler.
- DarkWS does not limit `auth:` attempts; see
  [Security](../security.md#authentication-attempts).
