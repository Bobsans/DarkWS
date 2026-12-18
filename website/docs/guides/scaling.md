---
title: Scaling out
---

# Scaling out

Start with two application instances, one Redis deployment and a WebSocket-capable proxy. A client keeps its socket on one instance until it reconnects. The next connection can land on either instance.

## 1. Share routing rules

Deploy the same actions and JSON schemas on both nodes. Use one identity source and derive the same session and group IDs. Store durable state such as [chat history](chat.md) in a shared database.

## 2. Connect both nodes

Follow [Redis setup](../server/redis.md) on each server. Use the same channel in the same environment. Separate test and production traffic.

<CodeExample name="server/redis" />

## 3. Verify delivery

Connect a publisher to node A and two listeners to node B. Put one listener in both groups and the other in neither. Subscribe to `document:changed` before invoking the action. Send the first publication below from A. Only the matching listener should receive it, once.

<CodeExample name="server/exclude" />

## 4. Recover after a gap

Reconnect a listener through the proxy and reload its data. Track queue drops on both nodes. Redis Pub/Sub does not replay a missed broadcast. Include a revision in updates if clients need to detect reordering or loss.
