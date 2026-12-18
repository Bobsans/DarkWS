namespace DarkWS.Client;

/// <summary>Point-in-time gauges and cumulative counters for this client.</summary>
public sealed class DarkWsClientStats {
    /// <summary>Current session state.</summary>
    public DarkWsClientState State { get; internal init; }
    /// <summary>In-flight operations including manual session commands.</summary>
    public int PendingRequests { get; internal init; }
    /// <summary>Active action subscriptions.</summary>
    public int Subscriptions { get; internal init; }
    /// <summary>Total connection attempts.</summary>
    public long ConnectionAttempts { get; internal init; }
    /// <summary>Total connections.</summary>
    public long Connections { get; internal init; }
    /// <summary>Total reconnections.</summary>
    public long Reconnections { get; internal init; }
    /// <summary>Total requests.</summary>
    public long Requests { get; internal init; }
    /// <summary>Total request errors.</summary>
    public long RequestErrors { get; internal init; }
    /// <summary>Total retries.</summary>
    public long Retries { get; internal init; }
    /// <summary>Total response timeouts.</summary>
    public long ResponseTimeouts { get; internal init; }
    /// <summary>Total notifications.</summary>
    public long Notifications { get; internal init; }
    /// <summary>Total subscription overflows.</summary>
    public long SubscriptionOverflows { get; internal init; }
    /// <summary>Total background errors.</summary>
    public long BackgroundErrors { get; internal init; }
    /// <summary>Total dropped errors.</summary>
    public long DroppedErrors { get; internal init; }
}

public sealed partial class DarkWsClient {
    private long _connectionAttempts;
    private long _connections;
    private long _reconnections;
    private long _requests;
    private long _requestErrors;
    private long _retries;
    private long _responseTimeouts;
    private long _notifications;
    private long _subscriptionOverflows;
    private long _backgroundErrors;
    private long _droppedErrors;
    private int _queuedObservers;

    /// <inheritdoc />
    public DarkWsClientStats Stats() {
        lock (_sync) {
            return new DarkWsClientStats {
                State = _state,
                PendingRequests = PendingRequestCount,
                Subscriptions = _subscriptions.Count,
                ConnectionAttempts = Interlocked.Read(ref _connectionAttempts),
                Connections = Interlocked.Read(ref _connections),
                Reconnections = Interlocked.Read(ref _reconnections),
                Requests = Interlocked.Read(ref _requests),
                RequestErrors = Interlocked.Read(ref _requestErrors),
                Retries = Interlocked.Read(ref _retries),
                ResponseTimeouts = Interlocked.Read(ref _responseTimeouts),
                Notifications = Interlocked.Read(ref _notifications),
                SubscriptionOverflows = Interlocked.Read(ref _subscriptionOverflows),
                BackgroundErrors = Interlocked.Read(ref _backgroundErrors),
                DroppedErrors = Interlocked.Read(ref _droppedErrors)
            };
        }
    }

    private void ObserveTraffic(Action callback) {
        if (Interlocked.Increment(ref _queuedObservers) > _options.NotificationQueueCapacity) {
            Interlocked.Decrement(ref _queuedObservers);
            ReportError(new DarkWsClientLimitException("Traffic observer queue is full."));
            return;
        }

        QueueEvent(() => {
            try {
                callback();
            } catch (Exception exception) {
                ReportError(exception);
            } finally {
                Interlocked.Decrement(ref _queuedObservers);
            }
        });
    }

    private void Log(string name, string category) {
        if (_options.Logger is { } logger) {
            try {
                logger(name, category);
            } catch {
                // Diagnostics must not interrupt delivery.
            }
        }
    }
}
