---
sidebar_position: 6
title: Redis backplane
---

# Redis backplane

With several server instances behind a load balancer, a broadcast published on one
instance must reach clients connected to the others. `DarkWS.Redis` and the Go Redis adapter distribute
broadcasts through Redis Pub/Sub.

**Redis protocol 1.0** is versioned independently of the WebSocket protocol.
Enable extensions only when every subscriber on the channel supports them.
See the [Redis wire specification](https://github.com/Bobsans/DarkWS/blob/main/protocol/redis.md).

## Install the adapter

<CodeExample name="install/redis" />

## Attach the backplane

Use the same literal channel on each node. A [mixed cluster](../guides/scaling.md) can contain both Go and ASP.NET Core servers. Register the backplane before accepting connections.

<CodeExample name="server/redis" />

## ASP.NET Core

- Use a unique channel per application and environment.
- Call `AddRedis` once; a second call throws `InvalidOperationException` instead of
  silently switching channels.
- The host owns the multiplexer and its lifetime.
- Handler code does not change.
- The configuration callback is optional; these are the defaults. Limits must be
  positive and are copied at registration.

The package requires StackExchange.Redis 2.13.17 or later and is tested against
2.13.17 and 3.5.15.

## Go

Install `github.com/Bobsans/DarkWS/go/v5/redis` in your [Go project](./go.md).
Configure both servers with the same Redis deployment, literal channel,
session IDs and group names. Before serving the WebSocket endpoint, attach
the backplane once in the function that runs your HTTP server.

The context limits startup. `UseBackplane` waits for Redis to confirm the
subscription. `s.Close()` releases it while the application owns `rdb`.
Use `s.Publish` as usual. A known local connection bypasses Redis. For every
other target the publishing instance delivers through its own subscription.
Redis distributes broadcasts only. Each server manages its own sessions.

`darkredis.Options` defaults to 256 queued messages and a 1 MiB envelope limit.
Inspect `bus.Stats()` for received, rejected, dropped and failed deliveries.
See the [complete Go example](https://github.com/Bobsans/DarkWS/blob/main/go/README.md#redis-and-mixed-clusters).

## Delivery guarantees

Redis Pub/Sub delivers **at most once**. Broadcasts published while an instance is
disconnected from Redis (restart, failover, network loss) never reach that
instance's clients, and nothing reports the gap.

Treat broadcasts as change notifications, not as the record of state. After
`IConnectionMultiplexer.ConnectionRestored`, as after a client reconnect, have
clients reload from the source of truth.

## Throughput and ordering

- Each instance runs up to 16 deliveries concurrently, so a slow recipient does not
  hold up unrelated broadcasts.
- Writes to one socket stay serialized, but broadcast order on a connection is not
  guaranteed. Include a version or sequence number when order matters.
- `PublishAsync` completes when Redis accepts the message, not after delivery. A
  `Connection` target on this instance, such as `Self`, is written locally and never
  reaches Redis.
- A Redis callback feeds a bounded local queue without waiting for delivery. It
  holds at most `QueueCapacity` messages; when full, the **new** message is dropped.
  There is no replay or disconnect on overflow, and other publishers remain independent.
- Serialized envelopes larger than `MaxMessageSizeBytes` are rejected by
  `PublishAsync` with `ArgumentException` before publishing. Oversize values sent by
  another publisher are dropped before deserialization.
- Queued wire payload is bounded by `QueueCapacity * MaxMessageSizeBytes`; up to 16
  more messages can be in active delivery. This is not a process memory limit:
  publisher serialization, dependency/network buffers, and application allocations
  are outside that queue. Also limit publication rate in the host.

The .NET `DarkWS.Redis` meter and Go `bus.Metrics()` expose counters tagged with `channel`.
Go returns cumulative snapshots. Omit the `reason` label when `Reason` is empty.

| Instrument | Meaning |
| --- | --- |
| `darkws.redis.received` | Messages observed by an active subscription, including dropped ones |
| `darkws.redis.dropped` | Incoming messages discarded, tagged with `reason=capacity` or `reason=oversize` |
| `darkws.redis.rejected` | Local publications rejected for exceeding the envelope size limit |

Both servers also expose `darkws.redis.published`, `darkws.redis.publish_errors` and
`darkws.redis.delivery_errors`. Configure `darkredis.Options.Logger` for structured
events. A failing listener affects only that delivery. The channel name appears in
metric labels, so use a non-sensitive name.

In .NET, observe these with `MeterListener` or an OpenTelemetry metrics exporter. A successful
publish still means only that Redis accepted the message; it cannot report a
subscriber's overflow. Size the limits and reload application state when gaps matter.

## Trust boundary

Anyone who can publish to the channel can send arbitrary notifications to clients on
every instance, including targeted sessions and groups.

- Isolate Redis by network access and restrict the channels with ACLs.
- Unique channel names separate environments but do not authorize anything.
- Logical database numbers do **not** isolate Pub/Sub channels
  ([Redis documentation](https://redis.io/docs/latest/develop/pubsub/#database--scoping)).
- `DarkWsOptions.MaxMessageSizeBytes` limits WebSocket input. The independent
  `DarkWsRedisOptions.MaxMessageSizeBytes` limits the complete Redis envelope.

## Wire format

See [Redis protocol 1.0](../redis-protocol.md#wire-format) for targets and exclusions.

## One subscription

A backplane supports one active subscription; DarkWS manages it for you. A custom
host that subscribes directly must unsubscribe before subscribing again, since a
repeated `SubscribeAsync` throws `InvalidOperationException`.
