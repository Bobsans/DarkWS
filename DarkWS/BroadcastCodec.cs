using System.Text.Json;
using DarkWS.Abstractions;

namespace DarkWS;

/// <summary>Strict Redis Protocol 1.0 codec, independent of application JSON options.</summary>
public static class BroadcastCodec {
    /// <summary>Validates and encodes a broadcast for a byte transport.</summary>
    public static byte[] Encode(BroadcastMessage message) {
        ArgumentNullException.ThrowIfNull(message);
        Validate(message);
        return JsonSerializer.SerializeToUtf8Bytes(message);
    }

    /// <summary>Rejects missing, duplicate or unknown routing keys before resolving any recipients.</summary>
    public static BroadcastMessage Decode(ReadOnlyMemory<byte> bytes) {
        using var doc = JsonDocument.Parse(bytes);
        var root = doc.RootElement;
        if (root.ValueKind != JsonValueKind.Object || !root.TryGetProperty("target", out var target)
            || target.ValueKind != JsonValueKind.Number || !target.TryGetInt32(out var kind)
            || !root.TryGetProperty("targetId", out _) || !root.TryGetProperty("action", out _)) {
            throw new JsonException("Missing or invalid routing fields");
        }
        var keys = new HashSet<string>(StringComparer.Ordinal);
        foreach (var field in root.EnumerateObject()) {
            if (!keys.Add(field.Name)) {
                throw new JsonException("Duplicate routing field");
            }
            switch (field.Name) {
                case "target" or "targetId" or "action" or "data":
                    break;
                case "groups" when kind == (int)BroadcastTargetType.Groups:
                    break;
                case "except" when kind == (int)BroadcastTargetType.Groups && field.Value.ValueKind == JsonValueKind.Object:
                    foreach (var item in field.Value.EnumerateObject()) {
                        if (item.Name is not ("connectionId" or "sessionId") || !keys.Add(item.Name)
                            || item.Value.ValueKind != JsonValueKind.String || string.IsNullOrWhiteSpace(item.Value.GetString())) {
                            throw new JsonException("Invalid exclusion");
                        }
                    }
                    break;
                default:
                    throw new JsonException("Invalid routing field");
            }
        }
        var message = root.Deserialize<BroadcastMessage>()!;
        Validate(message);
        return message;
    }

    internal static void Validate(BroadcastMessage message) {
        message.ValidateGroupSelection();
        ArgumentException.ThrowIfNullOrWhiteSpace(message.Action);
        var valid = message.TargetType switch {
            BroadcastTargetType.All or BroadcastTargetType.Groups => message.TargetId is null,
            BroadcastTargetType.Connection or BroadcastTargetType.Session or BroadcastTargetType.Group => !string.IsNullOrWhiteSpace(message.TargetId),
            _ => false
        };
        if (!valid) {
            throw new ArgumentException("Invalid broadcast selector", nameof(message));
        }
    }
}

/// <summary>Adapts a byte-oriented transport to the typed backplane contract.</summary>
public abstract class RawDarkWsBackplane : IDarkWsBackplane {
    /// <summary>Publishes an encoded envelope to all subscribers including this node.</summary>
    protected abstract ValueTask PublishAsync(ReadOnlyMemory<byte> bytes, CancellationToken cancellationToken);
    /// <summary>Starts receiving envelopes and waits for subscription readiness.</summary>
    protected abstract ValueTask SubscribeAsync(Func<ReadOnlyMemory<byte>, CancellationToken, ValueTask> listener, CancellationToken cancellationToken);
    /// <summary>Stops delivery and releases the subscription.</summary>
    public abstract ValueTask UnsubscribeAsync(CancellationToken cancellationToken = default);

    ValueTask IDarkWsBackplane.PublishAsync(BroadcastMessage message, CancellationToken cancellationToken) =>
        PublishAsync(BroadcastCodec.Encode(message), cancellationToken);

    ValueTask IDarkWsBackplane.SubscribeAsync(Func<BroadcastMessage, CancellationToken, ValueTask> listener, CancellationToken cancellationToken) =>
        SubscribeAsync((bytes, token) => listener(BroadcastCodec.Decode(bytes), token), cancellationToken);
}
