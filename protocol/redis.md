# DarkWS Redis Protocol 1.0

Server instances exchange broadcasts over one literal Redis Pub/Sub channel per
application and environment. Each publication carries one UTF-8 JSON object.
Only trusted publishers should have access. All nodes must agree on ID and group
namespaces. See [compatibility](compatibility.md) and [test vectors](test-vectors/redis.json).

## Envelope

```json
{
  "target": 4,
  "targetId": null,
  "action": "room:changed",
  "groups": ["team", "room"],
  "except": { "connectionId": "c1", "sessionId": "s1" },
  "data": { "revision": 7 }
}
```

Use these exact field names and fixed integer target values. Always emit
`target`, `targetId` and a nonblank string `action`. ID strings and group names
are nonblank and case-sensitive. Preserve optional `data` as JSON, including
explicit null. Application naming policies apply only inside the payload.

| target | targetId | Local recipients |
| --- | --- | --- |
| 0 | null | All connections |
| 1 | Connection ID | One connection |
| 2 | Session ID | All connections of the session |
| 3 | Group name | All members of the group |
| 4 | null | Union of the required `groups` array with optional `except` |

Only target 4 accepts `groups` or `except`. Use it even for one group with an
exclusion. Deliver once per selected connection regardless of overlapping group
membership. An empty group list selects nobody. Exclude a connection if it matches
either supplied `except.connectionId` or `except.sessionId`. Omit unused exclusion
fields. Reject invalid selectors and unsupported targets without widening delivery.
Require all three routing fields. Reject unknown or duplicate keys in the
envelope and in `except`, including duplicate keys with different values.
Keep application fields inside `data`.

## Delivery

Every subscribing instance, including the publisher, resolves recipients locally.
Send each selected socket a [WebSocket broadcast](websocket.md) containing
`id: "@"`, the action and the original data if present. Never forward routing
fields to clients or republish a received message. A publisher can deliver a
known local connection directly and skip Redis for that message.

Delivery is at most once. Publication does not acknowledge client receipt.
Disconnections, queue overflow or oversized envelopes can cause loss. There is
no ordering or replay guarantee. The default envelope limit is 1 MiB, independent
of the WebSocket receive limit. Drop invalid messages and continue consuming.

The vectors contain valid messages for every target and invalid group selectors.
Decode and re-encode valid messages preserving their JSON structure. Reject
invalid messages before delivery.
