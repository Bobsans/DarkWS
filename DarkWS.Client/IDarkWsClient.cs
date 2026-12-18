namespace DarkWS.Client;

/// <summary>One logical connection and server session. Safe for concurrent callers.</summary>
public interface IDarkWsClient : IDisposable, IAsyncDisposable {
    /// <summary>Current connection readiness.</summary>
    DarkWsClientState State { get; }

    /// <summary>Application requests and manual authentication commands, including waits and retries.</summary>
    int PendingRequestCount => throw new NotSupportedException();

    /// <summary>Ordered state transitions delivered outside the socket reader and internal locks.</summary>
    event EventHandler<DarkWsStateChangedEventArgs>? StateChanged;

    /// <summary>Background and subscriber errors. Request errors are returned through their tasks.</summary>
    event EventHandler<DarkWsClientErrorEventArgs>? Error;

    /// <summary>Starts or joins a connection cycle. Cancelling the wait does not stop other callers.</summary>
    Task ConnectAsync(CancellationToken cancellationToken = default);

    /// <summary>Skip backoff or replace an opening socket. A ready connection is kept.</summary>
    Task ReconnectAsync(CancellationToken cancellationToken = default) => ConnectAsync(cancellationToken);

    /// <summary>Read current gauges and cumulative counters across connection cycles.</summary>
    DarkWsClientStats Stats() => throw new NotSupportedException();

#pragma warning disable RS0026 // Omitted data and explicit null have different wire representations.
    /// <summary>Write an action without waiting for a response or retrying.</summary>
    Task SendActionAsync(string action, CancellationToken cancellationToken = default) => throw new NotSupportedException();

    /// <summary>Write an action with an explicit payload without waiting for a response.</summary>
    Task SendActionAsync(string action, object? payload, CancellationToken cancellationToken = default) => throw new NotSupportedException();

#pragma warning restore RS0026
    /// <summary>Write a JSON value or a raw text string without waiting for a response.</summary>
    Task SendAsync(object? data, bool jsonify = true, CancellationToken cancellationToken = default) => throw new NotSupportedException();

    /// <summary>Stops reconnect and closes the socket. Explicit ConnectAsync allows reuse.</summary>
    Task CloseAsync(CancellationToken cancellationToken = default);
    // These initial API overloads deliberately distinguish omitted payload from explicit null.
#pragma warning disable RS0026
    /// <summary>Sends a request without a payload and deserializes its required data field.</summary>
    Task<TResponse> RequestAsync<TResponse>(string action, CancellationToken cancellationToken = default);

    /// <summary>Sends a payload, including explicit null, and deserializes the required data field.</summary>
    Task<TResponse> RequestAsync<TResponse>(string action, object? payload, CancellationToken cancellationToken = default);

    /// <summary>Sends a request without a payload and waits for success, ignoring returned data.</summary>
    Task RequestAsync(string action, CancellationToken cancellationToken = default);

    /// <summary>Sends a payload and waits for success, ignoring returned data.</summary>
    Task RequestAsync(string action, object? payload, CancellationToken cancellationToken = default);
#pragma warning restore RS0026

#pragma warning disable RS0026
    /// <summary>Request typed data with per-call options and no payload.</summary>
    Task<TResponse> RequestWithOptionsAsync<TResponse>(string action, DarkWsRequestOptions options, CancellationToken cancellationToken = default) => throw new NotSupportedException();

    /// <summary>Request typed data with per-call options and an explicit payload.</summary>
    Task<TResponse> RequestWithOptionsAsync<TResponse>(string action, DarkWsRequestOptions options, object? payload, CancellationToken cancellationToken = default) => throw new NotSupportedException();

    /// <summary>Wait for success with per-call options and no payload.</summary>
    Task RequestWithOptionsAsync(string action, DarkWsRequestOptions options, CancellationToken cancellationToken = default) => throw new NotSupportedException();

    /// <summary>Wait for success with per-call options and an explicit payload.</summary>
    Task RequestWithOptionsAsync(string action, DarkWsRequestOptions options, object? payload, CancellationToken cancellationToken = default) => throw new NotSupportedException();
#pragma warning restore RS0026
    /// <summary>Waits for acknowledged authentication. The supplied token is not retained for reconnect.</summary>
    Task AuthenticateAsync(string token, CancellationToken cancellationToken = default);

    /// <summary>Disables automatic session authentication and waits for acknowledged logout.</summary>
    Task LogoutAsync(CancellationToken cancellationToken = default);

    /// <summary>Subscribes to an action, ignoring its optional payload. Dispose to unsubscribe.</summary>
    IDisposable On(string action, Action handler);

    /// <summary>Subscribes to typed action data. Callbacks run off the UI context, in delivery order.</summary>
    IDisposable On<T>(string action, Action<T> handler);

    /// <summary>Subscribes to async typed callbacks. Cancellation signals loss of the originating connection.</summary>
    IDisposable OnAsync<T>(string action, Func<T, CancellationToken, Task> handler);
}
