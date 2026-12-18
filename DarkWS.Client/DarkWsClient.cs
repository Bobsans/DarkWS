using System.Collections.Concurrent;
using System.Diagnostics;
using System.Net;
using System.Net.Sockets;
using System.Net.WebSockets;
using System.Runtime.CompilerServices;
using System.Text;
using System.Text.Json;
using System.Threading.Channels;

namespace DarkWS.Client;

/// <summary>A concurrent, lazy DarkWS client. One instance owns one server session.</summary>
public sealed partial class DarkWsClient : IDarkWsClient {
    private readonly object _sync = new();
    private readonly DarkWsClientOptions _options;
    private readonly SemaphoreSlim _authentication = new(1, 1);
    private readonly List<Subscription> _subscriptions = [];
    private readonly Channel<Action> _events = Channel.CreateUnbounded<Action>(new UnboundedChannelOptions { SingleReader = true });
    private readonly CancellationTokenSource _disposed = new();
    private Task? _eventTask;
    private Cycle? _cycle;
    private Task _stopping = Task.CompletedTask;
    private DarkWsClientState _state;
    private bool _closed;
    private bool _automaticAuthentication = true;
    private long _authenticationVersion;
    private int _pendingCount;
    private int _queuedErrors;
    private TaskCompletionSource _requestBoundary = new(TaskCreationOptions.RunContinuationsAsynchronously);

    /// <inheritdoc />
    public int PendingRequestCount => Volatile.Read(ref _pendingCount);

    /// <summary>Creates a client using default settings. No connection is opened.</summary>
    public DarkWsClient(Uri endpoint) : this(new DarkWsClientOptions { Endpoint = endpoint }) { }

    /// <summary>Validates and snapshots settings. No connection is opened.</summary>
    public DarkWsClient(DarkWsClientOptions options) {
        ArgumentNullException.ThrowIfNull(options);
        _options = options.Snapshot();
    }

    /// <inheritdoc />
    public DarkWsClientState State {
        get {
            lock (_sync) {
                return _state;
            }
        }
    }

    /// <inheritdoc />
    public event EventHandler<DarkWsStateChangedEventArgs>? StateChanged;

    /// <inheritdoc />
    public event EventHandler<DarkWsClientErrorEventArgs>? Error;

    /// <inheritdoc />
    public async Task ConnectAsync(CancellationToken cancellationToken = default) =>
        _ = await GetConnectionAsync(true, cancellationToken).ConfigureAwait(false);

    /// <inheritdoc />
    public async Task ReconnectAsync(CancellationToken cancellationToken = default) =>
        _ = await GetConnectionAsync(true, cancellationToken, restart: true).ConfigureAwait(false);

    private async Task<Connection> GetConnectionAsync(bool explicitly, CancellationToken cancellationToken, bool restart = false, Task? boundary = null) {
        cancellationToken.ThrowIfCancellationRequested();
        Task<Connection> ready;
        lock (_sync) {
            ThrowIfDisposed();
            if (boundary?.IsCompleted == true) {
                throw Closed();
            }

            if (_cycle is null) {
                if (_closed && !explicitly) {
                    throw Closed();
                }

                _closed = false;
                var cycle = new Cycle(_disposed.Token);
                _cycle = cycle;
                ChangeState(DarkWsClientState.Connecting);
                var previousStop = _stopping;
                cycle.Run = Task.Run(() => RunCycleAsync(cycle, previousStop));
            } else if (restart && _state != DarkWsClientState.Connected && _cycle.Wake is { } wake) {
                Observe(wake.CancelAsync());
            }

            ready = _cycle.Ready.Task;
        }

        try {
            return await ready.WaitAsync(_options.ConnectionTimeout, cancellationToken).ConfigureAwait(false);
        } catch (TimeoutException) {
            throw new DarkWsTimeoutException(DarkWsTimeoutStage.Connection);
        }
    }

    private Uri BuildEndpoint() {
        if (_options.Query is null) {
            return _options.Endpoint;
        }

        var builder = new UriBuilder(_options.Endpoint);
        var extra = string.Join("&", _options.Query().Select(pair =>
            Uri.EscapeDataString(pair.Key) + "=" + Uri.EscapeDataString(pair.Value)));
        if (extra.Length > 0) {
            builder.Query = builder.Query.Length > 1 ? builder.Query[1..] + "&" + extra : extra;
        }

        return builder.Uri;
    }

    private async Task RunCycleAsync(Cycle cycle, Task previousStop) {
        var attempt = 0;
        try {
            await previousStop.ConfigureAwait(false);
            while (!cycle.Stop.IsCancellationRequested && !cycle.Stopping) {
                using var connection = new Connection(cycle.Stop.Token);
                using var wake = CancellationTokenSource.CreateLinkedTokenSource(cycle.Stop.Token);
                lock (_sync) {
                    if (_cycle != cycle || cycle.Stopping) {
                        return;
                    }

                    Interlocked.Increment(ref _connectionAttempts);
                    cycle.Connection = connection;
                    cycle.Wake = wake;
                }

                Exception failure;
                var permanent = false;
                var establishing = true;
                var receive = Task.CompletedTask;
                var heartbeat = Task.CompletedTask;
                using var attemptTimeout = CancellationTokenSource.CreateLinkedTokenSource(connection.Token, wake.Token);
                try {
                    attemptTimeout.CancelAfter(_options.ConnectionTimeout);
                    var token = attemptTimeout.Token;
                    if (_options.ConfigureWebSocketOptionsAsync is { } configure) {
                        try {
                            await configure(connection.Socket.Options, token).AsTask().WaitAsync(token).ConfigureAwait(false);
                        } catch (Exception) when (!token.IsCancellationRequested) {
                            permanent = true;
                            throw new DarkWsConnectionException("Socket configuration failed.");
                        }
                    }

                    connection.Socket.Options.CollectHttpResponseDetails = true;
                    Uri endpoint;
                    try {
                        endpoint = BuildEndpoint();
                    } catch {
                        permanent = true;
                        throw new DarkWsConnectionException("Query configuration failed.");
                    }

                    await connection.Socket.ConnectAsync(endpoint, token).ConfigureAwait(false);
                    connection.RecordActivity();
                    connection.Authenticating = _options.AuthenticationTokenProvider is not null && AutomaticAuthenticationEnabled();
                    receive = ReceiveAsync(connection);
                    Exception? restoreFailure = null;
                    if (connection.Authenticating && _options.AuthenticationTokenProvider is { } provider) {
                        string? authenticationToken = null;
                        try {
                            var acquisition = provider(token).AsTask();
                            Observe(acquisition);
                            await Task.WhenAny(acquisition, receive).WaitAsync(token).ConfigureAwait(false);
                            if (receive.IsCompleted) {
                                await receive.ConfigureAwait(false);
                            }

                            authenticationToken = await acquisition.WaitAsync(token).ConfigureAwait(false);
                        } catch (Exception) when (!token.IsCancellationRequested) {
                            // Preserve the receiver's failure instead of treating it as a provider error.
                            if (receive.IsCompleted) {
                                await receive.ConfigureAwait(false);
                            }

                            if (!_options.AllowAnonymous) {
                                permanent = true;
                                throw new DarkWsConnectionException("Authentication token provider failed.");
                            }

                            restoreFailure = new DarkWsResponseException("auth:failed", null, "", "auth");
                        }

                        if (string.IsNullOrWhiteSpace(authenticationToken)) {
                            if (!_options.AllowAnonymous) {
                                permanent = true;
                                throw new DarkWsConnectionException("Authentication token provider returned no credentials.");
                            }
                        } else if (AutomaticAuthenticationEnabled()) {
                            try {
                                await ExchangeControlAsync(connection, authenticationToken, token, connecting: true).ConfigureAwait(false);
                            } catch (DarkWsResponseException exception) when (_options.AllowAnonymous) {
                                restoreFailure = exception;
                            }
                        }

                        connection.Authenticating = false;
                    }

                    lock (_sync) {
                        if (_cycle != cycle || cycle.Stopping) {
                            return;
                        }

                        token.ThrowIfCancellationRequested();
                        if (restoreFailure is not null) {
                            cycle.Ready.TrySetException(restoreFailure);
                            cycle.Ready = NewCompletion<Connection>();
                            ReportError(restoreFailure);
                        }

                        ChangeState(DarkWsClientState.Connected);
                        cycle.Ready.TrySetResult(connection);
                    }

                    establishing = false;
                    attempt = 0;
                    heartbeat = _options.DisableHeartbeat ? Task.Delay(Timeout.Infinite, connection.Token) : HeartbeatAsync(connection);
                    await await Task.WhenAny(receive, heartbeat).ConfigureAwait(false);
                    throw Closed(connection.Socket);
                } catch (Exception exception) {
                    // Callers arriving during teardown wait for the next connection instead of receiving this one.
                    lock (_sync) {
                        if (_cycle == cycle && cycle is { Stopping: false, Ready.Task.IsCompleted: true }) {
                            cycle.Ready = NewCompletion<Connection>();
                        }
                    }

                    permanent |= exception is DarkWsProtocolException or DarkWsClientLimitException or DarkWsResponseException ||
                        connection.Socket.HttpStatusCode is HttpStatusCode.Unauthorized or HttpStatusCode.Forbidden;
                    failure = connection.Failure ?? (exception is OperationCanceledException && !connection.Token.IsCancellationRequested && establishing
                        ? new DarkWsTimeoutException(DarkWsTimeoutStage.Connection)
                        : SafeFailure(exception));
                    connection.FailRequests(failure);
                    if (exception is DarkWsProtocolException protocol) {
                        await CloseOutputAsync(connection, protocol.CloseStatus).ConfigureAwait(false);
                    }
                } finally {
                    await attemptTimeout.CancelAsync().ConfigureAwait(false);
                    connection.Stop();
                    lock (_sync) {
                        foreach (var subscription in _subscriptions) {
                            subscription.ClearPending();
                        }
                    }

                    try {
                        await Task.WhenAll(receive, heartbeat).ConfigureAwait(false);
                    } catch {
                        /* Observed by the connection cycle. */
                    }
                }

                connection.FailRequests(failure);
                lock (_sync) {
                    connection.Detached.TrySetResult();
                    if (_cycle != cycle || cycle.Stopping) {
                        return;
                    }

                    cycle.Connection = null;
                    if (permanent || (!_options.Reconnect && !wake.IsCancellationRequested)) {
                        if (permanent) {
                            EndRequests();
                        }

                        cycle.Ready.TrySetException(failure);
                        _cycle = null;
                        _closed = true;
                        ChangeState(DarkWsClientState.Disconnected, failure);
                        ReportError(failure);
                        return;
                    }

                    if (cycle.Ready.Task.IsCompleted) {
                        cycle.Ready = NewCompletion<Connection>();
                    }

                    if (!wake.IsCancellationRequested) {
                        ChangeState(DarkWsClientState.Reconnecting, failure);
                        ReportError(failure);
                    }
                }

                var delay = Math.Min(30_000, _options.ReconnectTimeout.TotalMilliseconds * Math.Pow(2, Math.Min(attempt++, 15)));
                try {
                    await Task.Delay(TimeSpan.FromMilliseconds(delay * (0.5 + Random.Shared.NextDouble() * 0.5)), wake.Token).ConfigureAwait(false);
                } catch (OperationCanceledException) when (wake.IsCancellationRequested) {
                    attempt = 0;
                } finally {
                    lock (_sync) {
                        cycle.Wake = null;
                    }
                }
            }
        } catch (OperationCanceledException) when (cycle.Stop.IsCancellationRequested) {
            // Closing a cycle cancels delays and transport operations together.
        } finally {
            cycle.Ready.TrySetException(Closed());
            cycle.Stop.Dispose();
        }
    }

    private bool AutomaticAuthenticationEnabled() {
        lock (_sync) {
            return _automaticAuthentication;
        }
    }

    /// <inheritdoc />
#pragma warning disable RS0026 // Initial API: distinguish omitted payload from explicit null.
    public Task<TResponse> RequestAsync<TResponse>(string action, CancellationToken cancellationToken = default) =>
        RequestTypedAsync<TResponse>(action, null, false, cancellationToken);

    /// <inheritdoc />
    public Task<TResponse> RequestAsync<TResponse>(string action, object? payload, CancellationToken cancellationToken = default) =>
        RequestTypedAsync<TResponse>(action, payload, true, cancellationToken);

    /// <inheritdoc />
    public async Task RequestAsync(string action, CancellationToken cancellationToken = default) =>
        _ = await RequestCoreAsync(action, null, false, cancellationToken).ConfigureAwait(false);

    /// <inheritdoc />
    public async Task RequestAsync(string action, object? payload, CancellationToken cancellationToken = default) =>
        _ = await RequestCoreAsync(action, payload, true, cancellationToken).ConfigureAwait(false);
#pragma warning restore RS0026

    /// <inheritdoc />
    public async Task SendAsync(object? data, bool jsonify = true, CancellationToken cancellationToken = default) {
        cancellationToken.ThrowIfCancellationRequested();
        if (!jsonify && data is string text && (text == "logout" || text.StartsWith("auth:", StringComparison.Ordinal))) {
            throw new ArgumentException("Use AuthenticateAsync or LogoutAsync for session commands.", nameof(data));
        }

        var bytes = jsonify ? JsonSerializer.SerializeToUtf8Bytes(data, _options.JsonOptions)
            : Encoding.UTF8.GetBytes(data as string ?? throw new ArgumentException("Raw messages must be strings.", nameof(data)));
        await SendOneWayAsync(bytes, "", "", cancellationToken).ConfigureAwait(false);
    }

#pragma warning disable RS0026
    /// <inheritdoc />
    public Task SendActionAsync(string action, CancellationToken cancellationToken = default) =>
        SendActionCoreAsync(action, null, false, cancellationToken);

    /// <inheritdoc />
    public Task SendActionAsync(string action, object? payload, CancellationToken cancellationToken = default) =>
        SendActionCoreAsync(action, payload, true, cancellationToken);
#pragma warning restore RS0026

    private async Task SendActionCoreAsync(string action, object? payload, bool hasPayload, CancellationToken cancellationToken) {
        ArgumentException.ThrowIfNullOrWhiteSpace(action);
        cancellationToken.ThrowIfCancellationRequested();
        var id = Guid.NewGuid().ToString("N");
        await SendOneWayAsync(SerializeRequest(id, action, payload, hasPayload), action, id, cancellationToken).ConfigureAwait(false);
    }

    private async Task SendOneWayAsync(byte[] bytes, string action, string id, CancellationToken cancellationToken) {
        var connection = await GetConnectionAsync(false, cancellationToken).ConfigureAwait(false);
        var send = SendAsync(connection, bytes, cancellationToken, action: action, id: id);
        Observe(send);
        await send.WaitAsync(cancellationToken).ConfigureAwait(false);
    }

#pragma warning disable RS0026
    /// <inheritdoc />
    public Task<TResponse> RequestWithOptionsAsync<TResponse>(string action, DarkWsRequestOptions options, CancellationToken cancellationToken = default) =>
        RequestTypedAsync<TResponse>(action, null, false, cancellationToken, options);

    /// <inheritdoc />
    public Task<TResponse> RequestWithOptionsAsync<TResponse>(string action, DarkWsRequestOptions options, object? payload, CancellationToken cancellationToken = default) =>
        RequestTypedAsync<TResponse>(action, payload, true, cancellationToken, options);

    /// <inheritdoc />
    public async Task RequestWithOptionsAsync(string action, DarkWsRequestOptions options, CancellationToken cancellationToken = default) =>
        _ = await RequestCoreAsync(action, null, false, cancellationToken, options).ConfigureAwait(false);

    /// <inheritdoc />
    public async Task RequestWithOptionsAsync(string action, DarkWsRequestOptions options, object? payload, CancellationToken cancellationToken = default) =>
        _ = await RequestCoreAsync(action, payload, true, cancellationToken, options).ConfigureAwait(false);
#pragma warning restore RS0026

    private async Task<T> RequestTypedAsync<T>(string action, object? payload, bool hasPayload, CancellationToken cancellationToken, DarkWsRequestOptions? options = null) {
        var data = await RequestCoreAsync(action, payload, hasPayload, cancellationToken, options).ConfigureAwait(false);
        if (!data.HasValue) {
            throw new DarkWsProtocolException("The typed response has no data field.");
        }

        return data.Value.Deserialize<T>(_options.JsonOptions)!;
    }

    // Called under _sync. Old retries must not cross an explicit close or a permanent failure.
    private void EndRequests() {
        _requestBoundary.TrySetResult();
        _requestBoundary = new(TaskCreationOptions.RunContinuationsAsynchronously);
    }

    private async Task<JsonElement?> RequestCoreAsync(string action, object? payload, bool hasPayload, CancellationToken cancellationToken, DarkWsRequestOptions? options = null) {
        ArgumentException.ThrowIfNullOrWhiteSpace(action);
        Task boundary;
        lock (_sync) {
            ThrowIfDisposed();
            if (_closed) {
                throw Closed();
            }

            boundary = _requestBoundary.Task;
        }

        cancellationToken.ThrowIfCancellationRequested();
        if (Interlocked.Increment(ref _pendingCount) > _options.MaxPendingRequests) {
            Interlocked.Decrement(ref _pendingCount);
            throw new DarkWsClientLimitException("The pending request limit was reached.");
        }

        Interlocked.Increment(ref _requests);
        var started = new StrongBox<bool>();
        try {
            var defaults = _options.RequestOptions?.Invoke(action);
            var timeout = options?.Timeout ?? defaults?.Timeout ?? _options.RequestTimeout;
            var closedRetries = options?.ConnectionClosedRetries ?? defaults?.ConnectionClosedRetries ?? 0;
            var timeoutRetries = options?.TimeoutRetries ?? defaults?.TimeoutRetries ?? 0;
            var jitter = options?.RetryJitter ?? defaults?.RetryJitter ?? TimeSpan.Zero;
            ArgumentOutOfRangeException.ThrowIfNegative(closedRetries, nameof(DarkWsRequestOptions.ConnectionClosedRetries));
            ArgumentOutOfRangeException.ThrowIfNegative(timeoutRetries, nameof(DarkWsRequestOptions.TimeoutRetries));
            if (timeout != Timeout.InfiniteTimeSpan) {
                DarkWsClientOptions.ValidateTimeout(timeout, nameof(DarkWsRequestOptions.Timeout));
            }

            if (jitter != TimeSpan.Zero) {
                DarkWsClientOptions.ValidateTimeout(jitter, nameof(DarkWsRequestOptions.RetryJitter));
            }

            var retry = false;
            while (true) {
                cancellationToken.ThrowIfCancellationRequested();
                // User serializers run outside the transport retry filters.
                if (retry) {
                    Interlocked.Increment(ref _retries);
                    Log("darkws.client.retry", "request");
                }

                var id = Guid.NewGuid().ToString("N");
                var bytes = SerializeRequest(id, action, payload, hasPayload);
                Connection? connection = null;
                try {
                    connection = await GetConnectionAsync(retry, cancellationToken, boundary: boundary).ConfigureAwait(false);
                    return await ExchangeAsync(connection, id, action, bytes, timeout, cancellationToken, started).ConfigureAwait(false);
                } catch (DarkWsTimeoutException ex) when (ex.Stage == DarkWsTimeoutStage.Response && timeoutRetries > 0 && !boundary.IsCompleted) {
                    timeoutRetries--;
                } catch (Exception ex) when ((ex is DarkWsConnectionException or DarkWsTimeoutException { Stage: DarkWsTimeoutStage.Connection })
                    && closedRetries > 0 && !boundary.IsCompleted) {
                    closedRetries--;
                    // A write can fail before the reader has retired this socket.
                    if (connection is not null) {
                        await connection.Detached.Task.WaitAsync(cancellationToken).ConfigureAwait(false);
                    }
                }

                retry = true;
                if (jitter > TimeSpan.Zero) {
                    try {
                        await boundary.WaitAsync(TimeSpan.FromTicks(Random.Shared.NextInt64(jitter.Ticks)), cancellationToken).ConfigureAwait(false);
                        throw Closed();
                    } catch (TimeoutException) {
                        // The retry delay elapsed without a close.
                    }
                }
            }
        } catch (DarkWsConnectionException exception) when (started.Value) {
            Interlocked.Increment(ref _requestErrors);
            throw new DarkWsConnectionException(exception.Message, exception.CloseStatus, exception.CloseReason, exception.InnerException) { Sent = true };
        } catch {
            Interlocked.Increment(ref _requestErrors);
            throw;
        } finally {
            Interlocked.Decrement(ref _pendingCount);
        }
    }

    private byte[] SerializeRequest(string id, string action, object? payload, bool hasPayload) {
        using var stream = new MemoryStream();
        // The serializer takes escaping from the writer, not from JsonOptions, so the encoder is passed on explicitly.
        using (var writer = new Utf8JsonWriter(stream, new JsonWriterOptions { Encoder = _options.JsonOptions.Encoder })) {
            writer.WriteStartObject();
            writer.WriteString("id", id);
            writer.WriteString("action", action);
            if (hasPayload) {
                writer.WritePropertyName("data");
                JsonSerializer.Serialize(writer, payload, _options.JsonOptions);
            }

            writer.WriteEndObject();
        }

        return stream.ToArray();
    }

    private async Task<JsonElement?> ExchangeAsync(Connection connection, string id, string action, byte[] bytes, TimeSpan timeout, CancellationToken cancellationToken, StrongBox<bool> started) {
        var pending = new Pending(action);
        connection.Pending.TryAdd(id, pending);
        try {
            var send = SendAsync(connection, bytes, cancellationToken, started, action: action, id: id);
            Observe(send);
            // Caller cancellation stops waiting, never write already in progress on the shared socket.
            await send.WaitAsync(cancellationToken).ConfigureAwait(false);
            try {
                return await pending.Completion.Task.WaitAsync(timeout, cancellationToken).ConfigureAwait(false);
            } catch (TimeoutException exception) when (exception is not DarkWsTimeoutException) {
                Interlocked.Increment(ref _responseTimeouts);
                throw new DarkWsTimeoutException(DarkWsTimeoutStage.Response);
            }
        } finally {
            connection.Pending.TryRemove(id, out _);
        }
    }

    private async Task<bool> SendAsync(Connection connection, byte[] bytes, CancellationToken callerToken, StrongBox<bool>? started = null,
        bool onlyWhenIdle = false, string action = "", string id = "") {
        using var timeout = new CancellationTokenSource(_options.SendTimeout);
        using var queue = CancellationTokenSource.CreateLinkedTokenSource(timeout.Token, connection.Token, callerToken);
        try {
            await connection.SendGate.WaitAsync(queue.Token).ConfigureAwait(false);
        } catch (OperationCanceledException) {
            callerToken.ThrowIfCancellationRequested();
            if (connection.Token.IsCancellationRequested) {
                throw connection.Failure ?? Closed();
            }

            throw new DarkWsTimeoutException(DarkWsTimeoutStage.Send);
        }

        try {
            callerToken.ThrowIfCancellationRequested();
            if (connection.Token.IsCancellationRequested) {
                throw connection.Failure ?? Closed();
            }

            // A queued heartbeat may have been superseded by traffic while waiting for the send gate.
            if (onlyWhenIdle && connection.IdleTime < _options.PingInterval) {
                return false;
            }

            // Publish the write failure before aborting the socket; otherwise the reader can
            // observe the abort first and incorrectly classify it as a connection timeout.
            await using var deadline = timeout.Token.Register(() => connection.Fail(new DarkWsTimeoutException(DarkWsTimeoutStage.Send)));
            if (started is not null) {
                Volatile.Write(ref started.Value, true);
            }

            try {
                await connection.Socket.SendAsync(bytes.AsMemory(), WebSocketMessageType.Text, true, connection.Token).ConfigureAwait(false);
                connection.RecordActivity();
                if (!onlyWhenIdle && _options.OnSend is { } observer) {
                    ObserveTraffic(() => observer(action, id));
                }
            } catch (Exception exception) {
                var failure = connection.Failure ?? SafeFailure(exception);
                connection.Fail(failure);
                throw failure;
            }

            return true;
        } finally {
            connection.SendGate.Release();
        }
    }

    /// <inheritdoc />
    public Task AuthenticateAsync(string token, CancellationToken cancellationToken = default) {
        ArgumentException.ThrowIfNullOrWhiteSpace(token);
        return ChangeAuthenticationAsync(token, cancellationToken);
    }

    /// <inheritdoc />
    public Task LogoutAsync(CancellationToken cancellationToken = default) {
        return ChangeAuthenticationAsync(null, cancellationToken);
    }

    private async Task ChangeAuthenticationAsync(string? token, CancellationToken cancellationToken) {
        lock (_sync) {
            ThrowIfDisposed();
        }

        using var wait = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken, _disposed.Token);
        if (Interlocked.Increment(ref _pendingCount) > _options.MaxPendingRequests) {
            Interlocked.Decrement(ref _pendingCount);
            throw new DarkWsClientLimitException("The pending request limit was reached.");
        }

        // Logout starts only once it holds a pending slot, so a call rejected by the limit keeps the token provider.
        // This still runs synchronously at the call, before any await, so call order decides the version.
        long version;
        lock (_sync) {
            if (token is null) {
                _automaticAuthentication = false;
                _authenticationVersion++;
            }

            version = _authenticationVersion;
        }

        var entered = false;
        try {
            await _authentication.WaitAsync(wait.Token).ConfigureAwait(false);
            entered = true;
            var connection = await GetConnectionAsync(false, wait.Token).ConfigureAwait(false);
            await ExchangeControlAsync(connection, token, wait.Token).ConfigureAwait(false);
            if (token is not null) {
                lock (_sync) {
                    if (version == _authenticationVersion) {
                        _automaticAuthentication = true;
                    }
                }
            }
        } finally {
            if (entered) {
                _authentication.Release();
            }

            Interlocked.Decrement(ref _pendingCount);
        }
    }

    private async Task ExchangeControlAsync(Connection connection, string? token, CancellationToken cancellationToken, bool connecting = false) {
        var pending = new Pending(token is null ? "logout" : "auth");
        Volatile.Write(ref connection.Control, pending);
        var started = new StrongBox<bool>();
        var send = Task.CompletedTask;
        try {
            var bytes = Encoding.UTF8.GetBytes(token is null ? "logout" : "auth:" + token);
            send = SendAsync(connection, bytes, cancellationToken, started, action: pending.Action);
            Observe(send);
            await send.WaitAsync(cancellationToken).ConfigureAwait(false);
            try {
                await pending.Completion.Task.WaitAsync(_options.ControlTimeout ?? _options.RequestTimeout, cancellationToken).ConfigureAwait(false);
            } catch (TimeoutException exception) when (exception is not DarkWsTimeoutException) {
                throw new DarkWsTimeoutException(DarkWsTimeoutStage.Response);
            }
        } catch (Exception exception) when (exception is not DarkWsResponseException) {
            // A command still queued is dropped promptly and leaves the socket usable.
            if (!Volatile.Read(ref started.Value)) {
                try {
                    await send.ConfigureAwait(false);
                } catch {
                    /* The caller receives the original exception. */
                }
            }

            // System replies have no id. Once written, discard this socket rather than reuse an ambiguous acknowledgement.
            if (Volatile.Read(ref started.Value)) {
                connection.Fail(connecting && exception is OperationCanceledException && !connection.Token.IsCancellationRequested
                    ? new DarkWsTimeoutException(DarkWsTimeoutStage.Connection)
                    : SafeFailure(exception));
            }

            throw;
        } finally {
            Interlocked.CompareExchange(ref connection.Control, null, pending);
        }
    }

    /// <inheritdoc />
    public async Task CloseAsync(CancellationToken cancellationToken = default) {
        Task stopping;
        lock (_sync) {
            ThrowIfDisposed();
            _closed = true;
            EndRequests();
            if (_cycle is { } cycle) {
                _cycle = null;
                cycle.Stopping = true;
                cycle.Ready.TrySetException(Closed());
                cycle.Connection?.FailRequests(Closed());
                _stopping = Task.Run(() => StopCycleAsync(cycle));
            }

            ChangeState(DarkWsClientState.Disconnected);
            stopping = _stopping;
        }

        await stopping.WaitAsync(cancellationToken).ConfigureAwait(false);
    }

    private async Task StopCycleAsync(Cycle cycle) {
        if (cycle.Connection is { } connection) {
            await CloseOutputAsync(connection, WebSocketCloseStatus.NormalClosure).ConfigureAwait(false);
        }

        try {
            await cycle.Stop.CancelAsync();
        } catch (ObjectDisposedException) {
            /* Cycle already finished. */
        }

        cycle.Connection?.Stop();
        await cycle.Run.ConfigureAwait(false);
    }

    private async Task CloseOutputAsync(Connection connection, WebSocketCloseStatus status) {
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(connection.Token);
        timeout.CancelAfter(_options.CloseTimeout);
        var entered = false;
        try {
            await connection.SendGate.WaitAsync(timeout.Token).ConfigureAwait(false);
            entered = true;
            if (connection.Socket.State is WebSocketState.Open or WebSocketState.CloseReceived) {
                await connection.Socket.CloseOutputAsync(status, null, timeout.Token).ConfigureAwait(false);
            }

            if (status == WebSocketCloseStatus.NormalClosure) {
                await connection.PeerClosed.Task.WaitAsync(timeout.Token).ConfigureAwait(false);
            }
        } catch (Exception exception) when (exception is OperationCanceledException or WebSocketException or ObjectDisposedException) {
            // Graceful close is bounded; the cycle aborts the remaining transport work.
        } finally {
            if (entered) {
                connection.SendGate.Release();
            }
        }
    }

    /// <summary>Immediately stops network activity. Prefer DisposeAsync when awaiting network cleanup is possible.</summary>
    public void Dispose() {
        Cycle? cycle;
        Connection? connection = null;
        lock (_sync) {
            if (_state == DarkWsClientState.Disposed) {
                return;
            }

            _closed = true;
            EndRequests();
            cycle = _cycle;
            if (cycle is not null) {
                _cycle = null;
                cycle.Stopping = true;
                cycle.Ready.TrySetException(new ObjectDisposedException(nameof(DarkWsClient)));
                connection = cycle.Connection;
                _stopping = Task.WhenAll(_stopping, cycle.Run);
            }

            foreach (var subscription in _subscriptions.ToArray()) {
                subscription.Dispose();
            }

            _subscriptions.Clear();

            ChangeState(DarkWsClientState.Disposed);
            _events.Writer.TryComplete();
        }

        // Cancellation callbacks and inline continuations run outside the lock.
        if (cycle is not null) {
            try {
                cycle.Stop.Cancel();
            } catch (ObjectDisposedException) {
                /* Cycle already finished. */
            }

            connection?.Fail(new ObjectDisposedException(nameof(DarkWsClient)));
        }

        _disposed.Cancel();
    }

    /// <summary>Closes an open connection gracefully within CloseTimeout, then stops and awaits internal network tasks. Does not wait indefinitely for application callbacks.</summary>
    public async ValueTask DisposeAsync() {
        bool connected;
        lock (_sync) {
            connected = _state == DarkWsClientState.Connected && _cycle is not null;
        }

        // Only an open connection has a handshake to finish; connecting clients and an already
        // running close (which may be waiting for its own CloseTimeout) are interrupted instead.
        if (connected) {
            try {
                await CloseAsync().ConfigureAwait(false);
            } catch (Exception) {
                /* Disposal proceeds regardless. */
            }
        }

        Dispose();
        await _stopping.ConfigureAwait(false);
    }

    private void ThrowIfDisposed() => ObjectDisposedException.ThrowIf(_state == DarkWsClientState.Disposed, this);

    private static DarkWsConnectionException Closed(ClientWebSocket? socket = null) =>
        new("The DarkWS connection is closed.", socket?.CloseStatus, socket?.CloseStatusDescription);

    private static Exception SafeFailure(Exception exception) => exception is DarkWsConnectionException or DarkWsTimeoutException or DarkWsProtocolException or DarkWsClientLimitException or DarkWsResponseException
        ? exception
        : new DarkWsConnectionException($"The WebSocket transport failed: {Describe(exception)}.");

    // Types and error codes only: exception messages can contain the endpoint URI with its query token.
    private static string Describe(Exception exception) {
        var causes = new List<string>();
        for (var current = exception; current is not null; current = current.InnerException) {
            causes.Add(current switch {
                WebSocketException socket => $"WebSocketError.{socket.WebSocketErrorCode}",
                HttpRequestException http => http.StatusCode is { } status ? $"HTTP {(int)status}" : $"HttpRequestError.{http.HttpRequestError}",
                SocketException network => $"SocketError.{network.SocketErrorCode}",
                _ => current.GetType().Name
            });
        }

        return string.Join(" > ", causes);
    }

    private static TaskCompletionSource<T> NewCompletion<T>() {
        var completion = new TaskCompletionSource<T>(TaskCreationOptions.RunContinuationsAsynchronously);
        Observe(completion.Task);
        return completion;
    }

    private static void Observe(Task task) => _ = task.ContinueWith(t => _ = t.Exception,
        CancellationToken.None, TaskContinuationOptions.OnlyOnFaulted | TaskContinuationOptions.ExecuteSynchronously, TaskScheduler.Default);

    private sealed class Cycle(CancellationToken disposalToken) {
        internal CancellationTokenSource? Wake;
        internal readonly CancellationTokenSource Stop = CancellationTokenSource.CreateLinkedTokenSource(disposalToken);
        internal TaskCompletionSource<Connection> Ready = NewCompletion<Connection>();
        internal Task Run = Task.CompletedTask;
        internal Connection? Connection;
        internal volatile bool Stopping;
    }

    private sealed class Pending(string action) {
        internal readonly string Action = action;
        internal readonly TaskCompletionSource<JsonElement?> Completion = NewCompletion<JsonElement?>();
    }

    private sealed class Connection : IDisposable {
        internal readonly ClientWebSocket Socket = new();
        internal readonly SemaphoreSlim SendGate = new(1, 1);
        internal readonly ConcurrentDictionary<string, Pending> Pending = new();
        internal readonly TaskCompletionSource<bool> PeerClosed = NewCompletion<bool>();
        internal readonly TaskCompletionSource Detached = new(TaskCreationOptions.RunContinuationsAsynchronously);
        internal TaskCompletionSource<bool>? Pong;
        internal Pending? Control;
        internal volatile bool Authenticating;
        private readonly CancellationTokenSource _stop;
        internal readonly CancellationToken Token;
        private Exception? _failure;
        private long _lastActivity = Stopwatch.GetTimestamp();
        internal Exception? Failure => Volatile.Read(ref _failure);
        internal TimeSpan IdleTime => Stopwatch.GetElapsedTime(Volatile.Read(ref _lastActivity));

        internal void RecordActivity() => Interlocked.Exchange(ref _lastActivity, Stopwatch.GetTimestamp());

        internal Connection(CancellationToken cycleToken) {
            _stop = CancellationTokenSource.CreateLinkedTokenSource(cycleToken);
            Token = _stop.Token;
        }

        internal void FailRequests(Exception exception) {
            foreach (var pending in Pending.Values) {
                pending.Completion.TrySetException(exception);
            }

            Volatile.Read(ref Control)?.Completion.TrySetException(exception);
        }

        internal void Fail(Exception exception) {
            Interlocked.CompareExchange(ref _failure, exception, null);
            FailRequests(Failure!);
            Stop();
        }

        internal void Stop() {
            try {
                _stop.Cancel();
            } catch (ObjectDisposedException) {
                /* A concurrent close already released this connection. */
            }

            Socket.Abort();
        }

        public void Dispose() {
            Detached.TrySetResult();
            FailRequests(Failure ?? Closed());
            Stop();
            Socket.Dispose();
            _stop.Dispose();
            // SendGate may still be held by a write whose caller stopped waiting.
        }
    }
}
