namespace DarkWS;

/// <summary>Point-in-time readings. Durations and totals accumulate since server startup.</summary>
public sealed class DarkWsServerStats {
    internal DarkWsServerStats() { }

    /// <summary>Active connections.</summary>
    public long ActiveConnections { get; internal init; }
    /// <summary>Connections opened.</summary>
    public long ConnectionsOpened { get; internal init; }
    /// <summary>Connections closed.</summary>
    public long ConnectionsClosed { get; internal init; }
    /// <summary>Active requests.</summary>
    public long ActiveRequests { get; internal init; }
    /// <summary>Requests.</summary>
    public long Requests { get; internal init; }
    /// <summary>Completed.</summary>
    public long Completed { get; internal init; }
    /// <summary>Rejected.</summary>
    public long Rejected { get; internal init; }
    /// <summary>Failed.</summary>
    public long Failed { get; internal init; }
    /// <summary>Canceled.</summary>
    public long Canceled { get; internal init; }
    /// <summary>Request duration.</summary>
    public TimeSpan RequestDuration { get; internal init; }
    /// <summary>Malformed.</summary>
    public long Malformed { get; internal init; }
    /// <summary>Busy.</summary>
    public long Busy { get; internal init; }
    /// <summary>Queue overflows.</summary>
    public long QueueOverflows { get; internal init; }
    /// <summary>Authentication errors.</summary>
    public long AuthenticationErrors { get; internal init; }
    /// <summary>Authentication rejections.</summary>
    public long AuthenticationRejections { get; internal init; }
    /// <summary>Hook errors.</summary>
    public long HookErrors { get; internal init; }
    /// <summary>Broadcasts.</summary>
    public long Broadcasts { get; internal init; }
    /// <summary>Publish errors.</summary>
    public long PublishErrors { get; internal init; }
    /// <summary>Deliveries.</summary>
    public long Deliveries { get; internal init; }
    /// <summary>Write errors.</summary>
    public long WriteErrors { get; internal init; }
    /// <summary>Backplane received.</summary>
    public long BackplaneReceived { get; internal init; }
    /// <summary>Invalid broadcasts.</summary>
    public long InvalidBroadcasts { get; internal init; }
    /// <summary>Shutdown timeouts.</summary>
    public long ShutdownTimeouts { get; internal init; }
}

internal sealed class ServerCounters {
    internal long ActiveConnections;
    internal long ConnectionsOpened;
    internal long ConnectionsClosed;
    internal long ActiveRequests;
    internal long Requests;
    internal long Completed;
    internal long Rejected;
    internal long Failed;
    internal long Canceled;
    internal long RequestDuration;
    internal long Malformed;
    internal long Busy;
    internal long QueueOverflows;
    internal long AuthenticationErrors;
    internal long AuthenticationRejections;
    internal long HookErrors;
    internal long Broadcasts;
    internal long PublishErrors;
    internal long Deliveries;
    internal long WriteErrors;
    internal long BackplaneReceived;
    internal long InvalidBroadcasts;
    internal long ShutdownTimeouts;

    internal DarkWsServerStats Read() => new() {
        ActiveConnections = Interlocked.Read(ref ActiveConnections),
        ConnectionsOpened = Interlocked.Read(ref ConnectionsOpened),
        ConnectionsClosed = Interlocked.Read(ref ConnectionsClosed),
        ActiveRequests = Interlocked.Read(ref ActiveRequests),
        Requests = Interlocked.Read(ref Requests),
        Completed = Interlocked.Read(ref Completed),
        Rejected = Interlocked.Read(ref Rejected),
        Failed = Interlocked.Read(ref Failed),
        Canceled = Interlocked.Read(ref Canceled),
        RequestDuration = TimeSpan.FromTicks(Interlocked.Read(ref RequestDuration)),
        Malformed = Interlocked.Read(ref Malformed),
        Busy = Interlocked.Read(ref Busy),
        QueueOverflows = Interlocked.Read(ref QueueOverflows),
        AuthenticationErrors = Interlocked.Read(ref AuthenticationErrors),
        AuthenticationRejections = Interlocked.Read(ref AuthenticationRejections),
        HookErrors = Interlocked.Read(ref HookErrors),
        Broadcasts = Interlocked.Read(ref Broadcasts),
        PublishErrors = Interlocked.Read(ref PublishErrors),
        Deliveries = Interlocked.Read(ref Deliveries),
        WriteErrors = Interlocked.Read(ref WriteErrors),
        BackplaneReceived = Interlocked.Read(ref BackplaneReceived),
        InvalidBroadcasts = Interlocked.Read(ref InvalidBroadcasts),
        ShutdownTimeouts = Interlocked.Read(ref ShutdownTimeouts),
    };
}
