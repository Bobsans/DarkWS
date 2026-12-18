---
title: Sessions
---

# Sessions

Create a session after validating credentials in your [authenticator](authentication.md). Give it a stable ID for targeted delivery. Derive groups and claims from trusted application data.

<CodeExample name="server/session" />

In C#, implement `IDarkWsSession` and expose the authenticated principal. In Go, keep `Value` immutable. The server copies the group slice, but shares the object held in `Value`.

## Read the session in an action

The `message:send` action takes its user and account from the session. A client cannot change the sender by adding a user ID to the payload.

<CodeExample name="server/use-session" />

Go captures the session at admission. `server.SessionFromContext(ctx)` returns `nil` for an anonymous call. In .NET, `HandlerBase<AppSession>` and scoped services can use the typed session.

The session seen by an action is the one it was authorized with. An `auth:` or
`logout` that arrives while the action runs does not change it;
`IWebSocketConnection.Session` always shows the live value.

`HttpContext.User` follows the authenticator's decision: it is replaced on
authentication and logout, and a rejected upgrade leaves it anonymous.

## Group membership

Refresh claims by authenticating again. To change only groups on a Go server,
edit a connection snapshot and pass it to `s.Connections().Refresh(conn)`.
Already admitted actions retain the previous session. Update each affected
connection on its owning instance, including when Redis is enabled.

Group membership is read from `IDarkWsSession.Groups` when the connection is added
and after each re-authentication. If your application changes membership another
way, call `Refresh(connection)` on the injected `IDarkWsConnections`; see
[Broadcasts](broadcasts.md#connections-and-groups).

## Responsibilities of the application

DarkWS does not validate, expire, or revoke tokens:

- Token expiry or revocation does not close an existing connection. Enforce session
  lifetime and ongoing authorization in the application, for example by closing
  connections from a revocation handler.
- DarkWS does not limit `auth:` attempts; see
  [Security](../security.md#authentication-attempts).
