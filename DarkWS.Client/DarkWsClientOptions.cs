using System.Net.WebSockets;
using System.Text.Json;

namespace DarkWS.Client;

/// <summary>Settings captured when a client is constructed.</summary>
public sealed class DarkWsClientOptions {
    /// <summary>Absolute ws or wss endpoint, without user information or a fragment.</summary>
    public Uri Endpoint { get; set; } = null!;

    /// <summary>Maximum connection attempt and connection wait duration. Default: 30 seconds.</summary>
    public TimeSpan ConnectionTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Maximum send queue and write duration. Default: 30 seconds. InfiniteTimeSpan disables the deadline.</summary>
    public TimeSpan SendTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Response timeout after sending. Default: 60 seconds. InfiniteTimeSpan disables expiry.</summary>
    public TimeSpan RequestTimeout { get; set; } = TimeSpan.FromSeconds(60);

    /// <summary>Reply deadline for authentication and logout. Default: 30 seconds. Set null to inherit RequestTimeout.</summary>
    public TimeSpan? ControlTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Defaults evaluated once per application request, before sending.</summary>
    public Func<string, DarkWsRequestOptions?>? RequestOptions { get; set; }

    /// <summary>Additional query parameters evaluated for each connection. Values are URL encoded.</summary>
    public Func<IReadOnlyDictionary<string, string>>? Query { get; set; }

    /// <summary>Initial reconnect delay before jitter and exponential backoff, capped at 30 seconds.</summary>
    public TimeSpan ReconnectTimeout { get; set; } = TimeSpan.FromSeconds(1);

    /// <summary>Maximum graceful close duration. Default: five seconds.</summary>
    public TimeSpan CloseTimeout { get; set; } = TimeSpan.FromSeconds(5);

    /// <summary>Whether transport failures trigger reconnect. Default: true.</summary>
    public bool Reconnect { get; set; } = true;

    /// <summary>Idle time before sending a text ping, restarted by sent or received data. Default: 30 seconds.</summary>
    public TimeSpan PingInterval { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Maximum pong wait after writing a ping. Default: 30 seconds. InfiniteTimeSpan sends pings without requiring replies.</summary>
    public TimeSpan PongTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Maximum incoming message size, including all fragments. Default: 1 MiB. Use -1 for the platform limit.</summary>
    public int MaxMessageSizeBytes { get; set; } = 1024 * 1024;

    /// <summary>Maximum application requests, including connection waits. Default: 256.</summary>
    public int MaxPendingRequests { get; set; } = 256;

    /// <summary>Disable application-level heartbeat entirely.</summary>
    public bool DisableHeartbeat { get; set; }

    /// <summary>Only a literal pong completes a heartbeat. Set false to accept any inbound message.</summary>
    public bool RequirePong { get; set; } = true;

    /// <summary>Reject malformed text messages. Size and frame limits always apply.</summary>
    public bool StrictProtocol { get; set; } = true;

    /// <summary>Permit anonymous readiness after missing credentials or failed automatic login.</summary>
    public bool AllowAnonymous { get; set; }

    /// <summary>Receives event names and diagnostic categories without credentials or payloads.</summary>
    public Action<string, string>? Logger { get; set; }

    /// <summary>Observe broadcasts after automatic authentication, including missing data.</summary>
    public Action<string, JsonElement?>? OnMessage { get; set; }

    /// <summary>Observe sent action and id. Raw sends have empty metadata. Tokens are never included.</summary>
    public Action<string, string>? OnSend { get; set; }

    /// <summary>Maximum queued broadcasts per subscription and waiting background errors. Default: 256.</summary>
    public int NotificationQueueCapacity { get; set; } = 256;

    /// <summary>Payload and result serializer options. The client takes a copy. Default: Web defaults.</summary>
    public JsonSerializerOptions JsonOptions { get; set; } = new(JsonSerializerDefaults.Web);

    /// <summary>Configures each fresh socket before connecting. Must honor cancellation.</summary>
    public Func<ClientWebSocketOptions, CancellationToken, ValueTask>? ConfigureWebSocketOptionsAsync { get; set; }

    /// <summary>Gets a nonempty token for acknowledged authentication on each connection. Must honor cancellation.</summary>
    public Func<CancellationToken, ValueTask<string?>>? AuthenticationTokenProvider { get; set; }

    internal DarkWsClientOptions Snapshot() {
        if (Endpoint is null || !Endpoint.IsAbsoluteUri || Endpoint.Scheme is not ("ws" or "wss") || Endpoint.Fragment.Length != 0 || Endpoint.UserInfo.Length != 0) {
            throw new ArgumentException("Endpoint must be an absolute ws/wss URI without user information or a fragment.", nameof(Endpoint));
        }

        ValidateTimeout(ConnectionTimeout, nameof(ConnectionTimeout));
        if (SendTimeout != Timeout.InfiniteTimeSpan) {
            ValidateTimeout(SendTimeout, nameof(SendTimeout));
        }
        ValidateTimeout(ReconnectTimeout, nameof(ReconnectTimeout));
        if (ControlTimeout is { } control && control != Timeout.InfiniteTimeSpan) {
            ValidateTimeout(control, nameof(ControlTimeout));
        }
        if (RequestTimeout != Timeout.InfiniteTimeSpan) {
            ValidateTimeout(RequestTimeout, nameof(RequestTimeout));
        }

        ValidateTimeout(CloseTimeout, nameof(CloseTimeout));
        ValidateTimeout(PingInterval, nameof(PingInterval));
        if (PongTimeout != Timeout.InfiniteTimeSpan) {
            ValidateTimeout(PongTimeout, nameof(PongTimeout));
        }

        if (MaxMessageSizeBytes != -1) {
            ArgumentOutOfRangeException.ThrowIfNegativeOrZero(MaxMessageSizeBytes);
        }
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(MaxPendingRequests);
        ArgumentOutOfRangeException.ThrowIfNegativeOrZero(NotificationQueueCapacity);
        ArgumentNullException.ThrowIfNull(JsonOptions);
        var copy = (DarkWsClientOptions)MemberwiseClone();
        if (copy.MaxMessageSizeBytes == -1) {
            copy.MaxMessageSizeBytes = int.MaxValue;
        }
        copy.JsonOptions = new JsonSerializerOptions(JsonOptions);
        return copy;
    }

    internal static void ValidateTimeout(TimeSpan value, string name) {
        if (value.TotalMilliseconds is < 1 or > uint.MaxValue - 1) {
            throw new ArgumentOutOfRangeException(name, "Timeout must be between 1 and 4294967294 milliseconds.");
        }
    }
}

/// <summary>Per-call overrides. Null fields inherit action defaults. Only retry idempotent operations.</summary>
public sealed class DarkWsRequestOptions {
    /// <summary>Reply timeout for each attempt, or Timeout.InfiniteTimeSpan to disable it.</summary>
    public TimeSpan? Timeout { get; init; }

    /// <summary>Additional attempts after connection loss or connection wait timeout. Default zero.</summary>
    public int? ConnectionClosedRetries { get; init; }

    /// <summary>Additional attempts after a reply timeout. Default zero.</summary>
    public int? TimeoutRetries { get; init; }

    /// <summary>Maximum random delay before a retry. Default zero.</summary>
    public TimeSpan? RetryJitter { get; init; }
}
