---
title: Redis
---

# Redis

Redis protocol 1.0 describes the JSON message exchanged by servers on one Pub/Sub channel. Each subscribing server resolves the target against its own connections. Clients receive a regular [WebSocket broadcast](protocol.md#json-messages).

## Example

```json
{
  "target": 4,
  "targetId": null,
  "action": "document:changed",
  "data": { "documentId": 7 },
  "groups": ["account:42", "editors"],
  "except": { "connectionId": "c1" }
}
```

Deliver to either group once per connection, excluding `c1`. The sender must agree with the subscribers on the exact group IDs and application JSON.

## Wire format

The Redis envelope uses fixed JSON settings, independent of the application's
`JsonOptions`:

| Field | Meaning |
| --- | --- |
| `target` | `0` All, `1` Connection, `2` Session, `3` Group, `4` Groups |
| `targetId` | Connection, session, or group id; null for All and Groups |
| `action` | Broadcast action |
| `data` | Application payload, serialized with the application's `JsonOptions` |
| `groups` | Group names (Groups only) |
| `except` | Optional `connectionId` and `sessionId` exclusions (Groups only) |

The numeric targets never change.

Group unions and **every** target with an exclusion use `target: 4`, even for a
single group. Instances older than 5.0 reject this target and skip delivery rather
than ignore the exclusion. Upgrade every server sharing a channel before using
`Groups`, `ExceptConnection`, or `ExceptSession`, or roll out on a new channel.
Messages without exclusions keep the older single-target format.

See the [wire specification](https://github.com/Bobsans/DarkWS/blob/main/protocol/redis.md) and [operational limits](server/redis.md).
