using System.Text.Json;

namespace DarkWS;

/// <summary>Validated startup settings for serialization, limits, and wire errors; supports the standard .NET Options pipeline.</summary>
public sealed class DarkWsOptions {
    /// <summary>Default complete incoming message limit: 1 MiB (1048576 bytes).</summary>
    public const int DefaultMaxMessageSizeBytes = 1024 * 1024;

    /// <summary>Complete incoming message limit including fragments. Default 1 MiB; must be positive.</summary>
    public int MaxMessageSizeBytes { get; set; } = DefaultMaxMessageSizeBytes;

    /// <summary>JSON settings for envelopes and payloads. Defaults to web conventions; must not be null.</summary>
    public JsonSerializerOptions JsonOptions { get; set; } = new(JsonSerializerDefaults.Web);

    /// <summary>Allows null payloads for reference parameters regardless of nullable annotations. Default false enforces annotations. Missing data is also treated as null; non-nullable value types still cannot receive CLR null.</summary>
    public bool AllowNullPayloads { get; set; }

    /// <summary>Maximum in-flight requests per connection. Default 16; range 1 to int.MaxValue - 4. As many more requests can queue, with four extra places reserved for commands.</summary>
    public int MaxConcurrentRequestsPerConnection { get; set; } = 16;

    /// <summary>Runs action processing on the thread pool so synchronous handlers do not block dispatch. Default false; the per-connection request limit still applies.</summary>
    public bool RunActionsOnThreadPool { get; set; }

    /// <summary>Longest time a request waits for a free place in a full connection queue before BusyError. Default 5 seconds; must be a positive timer duration.</summary>
    public TimeSpan RequestQueueTimeout { get; set; } = TimeSpan.FromSeconds(5);

    /// <summary>Transport keep-alive interval. Default 30 seconds; must be a positive timer duration.</summary>
    public TimeSpan KeepAliveInterval { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Transport PONG deadline on .NET 9 and later. Default 30 seconds; unused on .NET 8.</summary>
    public TimeSpan KeepAliveTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Pending-read deadline on every runtime. Default 2 minutes; data fragments reset it. Idle clients must send application traffic.</summary>
    public TimeSpan ReceiveIdleTimeout { get; set; } = TimeSpan.FromMinutes(2);

    /// <summary>Write deadline after the connection's send lock is acquired; time spent queued behind other messages of the same connection is not counted. Default 30 seconds; expiration aborts the connection.</summary>
    public TimeSpan SendTimeout { get; set; } = TimeSpan.FromSeconds(30);

    /// <summary>Maximum simultaneous recipient writes per local broadcast. Default 32.</summary>
    public int MaxConcurrentBroadcastSends { get; set; } = 32;

    /// <summary>Per-recipient broadcast write deadline after the connection's send lock is acquired; time spent queued behind other messages of the same connection is not counted. Default 10 seconds; expiration aborts that recipient.</summary>
    public TimeSpan BroadcastSendTimeout { get; set; } = TimeSpan.FromSeconds(10);

    /// <summary>Negotiates permessage-deflate with clients that offer it, without server context takeover, so each message is compressed on its own. Default false. Costs CPU and memory per connection; do not enable when one message mixes secrets with attacker-controlled text.</summary>
    public bool EnableCompression { get; set; }

    /// <summary>Shared deadline for cancellation, close hooks, and handshake. Default 10 seconds; uncooperative tasks retain resources until completion.</summary>
    public TimeSpan ShutdownTimeout { get; set; } = TimeSpan.FromSeconds(10);

    /// <summary>Browser origins allowed to open the DarkWS endpoint, such as https://app.example.com, compared case-insensitively. A listed-out Origin gets HTTP 403 before authentication; requests without an Origin header (non-browser clients) are accepted. An empty list requires a matching host and port.</summary>
    public IList<string> AllowedOrigins { get; } = new List<string>();

    /// <summary>Connection token query parameter. Default token; must not be blank.</summary>
    public string AuthenticationQueryParameter { get; set; } = "token";

    /// <summary>Accepts an anonymous WebSocket when upgrade authentication throws. Default false returns HTTP 401. Request/shutdown cancellation is always propagated.</summary>
    public bool AcceptAnonymousOnUpgradeAuthenticationException { get; set; }

    /// <summary>Keeps the current session, HTTP user, and membership indexes when auth: is rejected or throws. Default false clears them. Failed attempts still return auth:failed; explicit logout always clears the session.</summary>
    public bool KeepSessionOnFailedAuthentication { get; set; }

    /// <summary>Unknown action error code. Default darkws:error:invalid-action.</summary>
    public string InvalidActionError { get; set; } = "darkws:error:invalid-action";

    /// <summary>Invalid envelope or payload code. Default darkws:error:invalid-request.</summary>
    public string InvalidRequestError { get; set; } = "darkws:error:invalid-request";

    /// <summary>Authentication-required error code. Default darkws:error:authorization-required.</summary>
    public string AuthorizationRequiredError { get; set; } = "darkws:error:authorization-required";

    /// <summary>Unexpected handler failure code. Default darkws:error:request-failed.</summary>
    public string RequestFailedError { get; set; } = "darkws:error:request-failed";

    /// <summary>Code for a request rejected because the connection queue stayed full for RequestQueueTimeout. Default darkws:error:busy.</summary>
    public string BusyError { get; set; } = "darkws:error:busy";
}
