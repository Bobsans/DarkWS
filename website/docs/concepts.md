---
title: Core concepts
---

# Core concepts

## Connection and session

A WebSocket connection identifies one open socket. A [session](server/sessions.md) identifies the signed-in user for routing and authorization. Two tabs may have separate connections with the same session ID. A reconnect always creates a new connection. Restore credentials before sending protected requests.

## Actions and replies

A client names an [action](server/handlers.md) and supplies JSON. The SDK assigns a request ID so several calls can run concurrently. A reply with that ID completes one call, even if replies arrive out of order. An error carries a public code and optional details.

<CodeExample name="client/sum" />

`math:sum` returns an object with a `value` field. A bare number would be a different API. Agree on field names, types and the distinction between omitted `data` and JSON `null` before mixing SDKs. See the [complete example](getting-started.md).

## Broadcasts and groups

A [broadcast](server/broadcasts.md) is a separate event, even when an action triggers it. A session can belong to several groups. A group union delivers one copy per matching connection. Subscribe before triggering the event. Refresh state after a gap.

## Two protocols

The [WebSocket protocol](protocol.md) connects clients to servers. The optional [Redis backplane](server/redis.md) forwards broadcasts between servers. It leaves sockets, sessions and application data on their owners. Each protocol has its own compatibility rules.
