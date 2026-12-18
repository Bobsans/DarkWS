using System.Text.Json;
using DarkWS.Abstractions;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Options;

namespace DarkWS;

internal sealed class Broadcaster(
    IDarkWsBackplane backplane,
    DarkWsServer server,
    ConnectionStorage storage,
    IOptions<DarkWsOptions> options,
    ILogger<Broadcaster> logger
) : IBroadcaster {
    private readonly DarkWsOptions _options = options.Value;

    // DarkWsTestHost records every publish here, including ones delivered without the backplane.
    internal Action<BroadcastMessage>? Published { get; set; }

    public Task PublishAsync(BroadcastTarget target, string action, CancellationToken cancellationToken) {
        return PublishTargetAsync<object>(target, action, false, null, cancellationToken);
    }

    public Task PublishAsync<T>(BroadcastTarget target, string action, T? data, CancellationToken cancellationToken) {
        return PublishTargetAsync(target, action, true, data, cancellationToken);
    }

    // Overloads with data always send a data field: null becomes JSON null rather than a missing field.
    private Task PublishTargetAsync<T>(BroadcastTarget target, string action, bool hasData, T? data, CancellationToken cancellationToken) {
        ArgumentNullException.ThrowIfNull(target);
        ArgumentException.ThrowIfNullOrWhiteSpace(action);
        cancellationToken.ThrowIfCancellationRequested();
        if (target.GroupNames is { Count: 0 }) {
            return Task.CompletedTask;
        }

        if (!server.CanPublish) {
            throw new InvalidOperationException("The DarkWS server is stopping");
        }
        Interlocked.Increment(ref server.Counters.Broadcasts);
        // A local connection (HandlerBase.Self included) needs no round trip through Redis and every other instance.
        // Its data, often a megabyte-sized sync answer, is serialized once, straight to the bytes the socket sends.
        // Like backplane delivery, the publisher's token does not cancel the write once it has started.
        if (target.Type == BroadcastTargetType.Connection && storage.Find(target.Id!) is { } connection) {
            Published?.Invoke(CreateMessage(target, action, hasData ? ToElement(data) : null));
            object notification = hasData ? new BroadcastActionMessage<T>(action, data) : new BroadcastActionMessage(action);
            return SendAllAsync([connection], JsonSerializer.SerializeToUtf8Bytes(notification, _options.JsonOptions), CancellationToken.None).AsTask();
        }

        var message = CreateMessage(target, action, hasData ? ToElement(data) : null);
        Published?.Invoke(message);
        return PublishMessageAsync(message, cancellationToken);
    }

    private async Task PublishMessageAsync(BroadcastMessage message, CancellationToken cancellationToken) {
        try {
            await backplane.PublishAsync(message, cancellationToken);
        } catch {
            if (backplane is not InMemoryDarkWsBackplane) {
                Interlocked.Increment(ref server.Counters.PublishErrors);
            }
            throw;
        }
    }

    // Only unions and exclusions need the Groups envelope; other targets keep the format old Redis nodes read.
    private static BroadcastMessage CreateMessage(BroadcastTarget target, string action, JsonElement? data) {
        return target.Type == BroadcastTargetType.Groups || target.Except is not null
            ? new BroadcastMessage(BroadcastTargetType.Groups, null, action, data) { GroupNames = target.GroupNames ?? [target.Id!], Except = target.Except }
            : new BroadcastMessage(target.Type, target.Id, action, data);
    }

    private JsonElement ToElement<T>(T? data) {
        return JsonSerializer.SerializeToElement(data, _options.JsonOptions);
    }

    internal async ValueTask DeliverAsync(
        BroadcastMessage message,
        CancellationToken cancellationToken
    ) {
        try {
            BroadcastCodec.Validate(message);
        } catch {
            Interlocked.Increment(ref server.Counters.InvalidBroadcasts);
            throw;
        }
        if (backplane is not InMemoryDarkWsBackplane) {
            Interlocked.Increment(ref server.Counters.BackplaneReceived);
        }
        var connections = message.TargetType switch {
            BroadcastTargetType.All => storage.GetAll(),
            BroadcastTargetType.Connection => storage.GetByConnection(RequireTargetId(message)),
            BroadcastTargetType.Session => storage.GetBySession(RequireTargetId(message)),
            BroadcastTargetType.Group => storage.GetByGroup(RequireTargetId(message)),
            BroadcastTargetType.Groups => storage.GetByGroups(message.GroupNames!, message.Except),
            _ => throw new ArgumentOutOfRangeException(nameof(message), message.TargetType, null)
        };
        if (connections.Count == 0) {
            return;
        }

        object notification = message.Data.HasValue
            ? new BroadcastActionMessage<JsonElement>(message.Action, message.Data.Value)
            : new BroadcastActionMessage(message.Action);
        await SendAllAsync(connections, JsonSerializer.SerializeToUtf8Bytes(notification, _options.JsonOptions), cancellationToken);
    }

    private async ValueTask SendAllAsync(IReadOnlyCollection<IWebSocketConnection> connections, byte[] bytes, CancellationToken cancellationToken) {
        // A failed recipient must not prevent delivery to the rest of the snapshot.
        Exception? first = null;
        var settings = new ParallelOptions {
            MaxDegreeOfParallelism = _options.MaxConcurrentBroadcastSends,
            CancellationToken = cancellationToken
        };
        // Enqueue a targeted write synchronously so it cannot be overtaken by a later reply.
        if (connections.Count == 1) {
            cancellationToken.ThrowIfCancellationRequested();
            await SendOneAsync(connections.First(), cancellationToken);
            cancellationToken.ThrowIfCancellationRequested();
        } else {
            await Parallel.ForEachAsync(connections, settings, SendOneAsync);
        }
        if (first is not null) {
            System.Runtime.ExceptionServices.ExceptionDispatchInfo.Capture(first).Throw();
        }

        async ValueTask SendOneAsync(IWebSocketConnection connection, CancellationToken _) {
            if (!connection.IsOpen) {
                return;
            }
            try {
                if (connection is WebSocketConnection owned) {
                    await owned.SendAsync(bytes, _options.BroadcastSendTimeout, CancellationToken.None);
                } else {
                    using var timeout = new CancellationTokenSource(_options.BroadcastSendTimeout);
                    try {
                        await connection.SendAsync(bytes, timeout.Token);
                    } catch (OperationCanceledException error) when (timeout.IsCancellationRequested) {
                        try {
                            connection.Abort();
                        } catch (Exception abortError) {
                            logger.LogWarning(abortError, "Cannot abort {ConnectionId} after a broadcast timeout", connection.Id);
                        }
                        throw new TimeoutException("Broadcast send timed out", error);
                    }
                }
                Interlocked.Increment(ref server.Counters.Deliveries);
            } catch (Exception error) {
                if (connection is not WebSocketConnection { Counters: not null }) {
                    Interlocked.Increment(ref server.Counters.WriteErrors);
                }
                Interlocked.CompareExchange(ref first, error, null);
                if (error is TimeoutException) {
                    logger.LogWarning(error, "Broadcast to {ConnectionId} timed out", connection.Id);
                } else {
                    logger.LogWarning(error, "Cannot broadcast to {ConnectionId}", connection.Id);
                }
            }
        }
    }

    private static string RequireTargetId(BroadcastMessage message) {
        return !string.IsNullOrWhiteSpace(message.TargetId)
            ? message.TargetId
            : throw new InvalidOperationException($"Target id is required for {message.TargetType}");
    }
}
