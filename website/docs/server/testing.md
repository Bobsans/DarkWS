---
sidebar_position: 7
title: Testing handlers
---

# Testing handlers

For a cross-SDK check of `math:sum`, start with the [server and broadcast](../getting-started.md). In Go, extract the action into `registerSum` and run the test with `go test`. In C#, install `DarkWS.Testing` and use NUnit assertions.

<CodeExample name="start/test" />

## Go testing host

Import `github.com/Bobsans/DarkWS/go/v5/testing` as `dwtest` alongside Go's
standard `testing` package. This standalone test runs without a network listener.

<CodeExample name="testing/host" />

Register actions and filters on `host.Server`. Pass nil to `CreateConnection`
for an anonymous call. Optionally supply an HTTP request as the second argument.
Each invocation runs the server's request validation, authorization, binding,
scope initializers, filters and response serialization.

- `host.Invoke(ctx, conn, id, action, ...)` accepts an explicit request ID.
- `host.Request(ctx, conn, action, ...)` generates an ID and returns the matching
  envelope. Inspect `response.Error` for a server rejection. `dwtest.Request[T]`
  decodes the result and returns a `*client.ResponseError` on rejection.
- `host.Broadcasts()` includes publications without recipients and direct
  self-delivery. `conn.SentMessages()` captures only messages delivered to that
  connection. Both return independent snapshots.
- `host.CreateScope(ctx, conn)` supplies a context and release function for
  calling a handler directly, bypassing authorization and filters.

Use the live client test above for upgrades, authentication commands, hooks,
transport timeouts and frame limits. The in-process server rejects HTTP upgrades
and external backplanes.

## DarkWS.Testing

`DarkWS.Testing` runs handlers without an HTTP server, a WebSocket, or Redis. It has
no test framework dependency, so it works with NUnit, xUnit, MSTest, or anything else.

<CodeExample name="testing/install" />

## Invoke an action through the pipeline

`DarkWsTestHost` builds a service provider with your DarkWS registrations and invokes
registered actions exactly as the server does:

<CodeExample name="testing/invoke" />

`InvokeAsync` uses the real registration, authorization, JSON binding, scope
initializers, action filters, error mapping, serialization, and async scope disposal.
Each invocation creates a fresh message scope. The optional second constructor
argument configures `DarkWsOptions`, for example `options => options.AllowNullPayloads = true`.
`host.Services` is the root service provider.

`RequestAsync` does the same and returns the response envelope, matched by request
id, so broadcasts the action sends to the connection do not get in the way:

<CodeExample name="testing/response" />

It returns null when the invocation ends without a response, as a cancelled one can.

## Authenticated calls

Pass a session to `CreateConnection`. Its principal must be authenticated
(`Identity.IsAuthenticated` is true):

<CodeExample name="testing/authenticate" />

The session of a test connection is fixed at creation.

## Broadcasts

`host.Broadcasts` records every published broadcast with its target and JSON data.
The real broadcaster also routes them to connections created by the host, so their
`SentMessages` contain both responses and broadcast envelopes (`id` is `"@"`):

<CodeExample name="testing/broadcast" />

Create several connections with different sessions and groups to verify targeting.
Captured byte arrays are copies; treat them as read-only.

## Unit-test a handler directly

To call a handler method without the dispatcher, initialize its context from a scope:

<CodeExample name="testing/unit" />

`scope.Services` resolves constructor dependencies and registered handlers. Direct
initialization sets the connection, session, cancellation, services, and broadcaster,
but skips registration, authorization, scope initializers, and filters, and the action
metadata is null. Use `InvokeAsync` when those checks matter. Keep the scope alive
until you have inspected or written the result.

## What the host does not cover

The host always uses an isolated in-memory backplane, even if your configuration
registers Redis. It does not run hosted services, HTTP middleware, authentication
exchanges, connection lifecycle hooks, transport queues and timeouts, or frame
limits. Cover those with integration tests against a real server, for example with
`WebApplicationFactory` and `DarkWS.Client`.

Configure recipients before invoking concurrent actions, and await all invocations
and dispose manual scopes before disposing the host.
