using System.Diagnostics;
using System.Net.WebSockets;
using System.Security.Claims;
using System.Text;
using System.Text.Json;
using System.Threading.Channels;
using DarkWS.Abstractions;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Options;

namespace DarkWS;

internal sealed class WebSocketHandler(
    DarkWsActionRegistry actions,
    DarkWsServer server,
    ConnectionStorage storage,
    IBroadcaster broadcaster,
    IEnumerable<DarkWsConnectionHooks> hooks,
    IOptions<DarkWsOptions> options,
    ILogger<WebSocketHandler> logger
) {
    internal const int CommandReserve = 4;
    private static readonly byte[] _ping = "ping"u8.ToArray();
    private static readonly byte[] _pong = "pong"u8.ToArray();
    private static readonly byte[] _auth = "auth:"u8.ToArray();
    private static readonly byte[] _authSuccess = "auth:success"u8.ToArray();
    private static readonly byte[] _authFailed = "auth:failed"u8.ToArray();
    private static readonly byte[] _logout = "logout"u8.ToArray();
    private static readonly byte[] _logoutSuccess = "logout:success"u8.ToArray();
    private readonly DarkWsOptions _options = options.Value;

    public IBroadcaster Broadcaster { get; } = broadcaster;

    public async Task AcceptAsync(
        WebSocketConnection connection,
        CancellationToken cancellationToken = default
    ) {
        var lifetime = server.Register(connection);
        if (lifetime is null) {
            connection.Dispose();
            return;
        }
        List<Task>? tasks = null;
        CancellationTokenSource? requests = null;
        SemaphoreSlim? requestPlaces = null;
        using var reading = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken, lifetime.Force.Token);
        Task? reader = null;
        Task? admission = null;
        Task? replies = null;

        try {
            tasks = [];
            requests = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken, lifetime.Force.Token);
            using var dispatch = CancellationTokenSource.CreateLinkedTokenSource(requests.Token, lifetime.Drain.Token);
            requestPlaces = new SemaphoreSlim(_options.MaxConcurrentRequestsPerConnection, _options.MaxConcurrentRequestsPerConnection);
            connection.Counters = server.Counters;
            storage.Add(connection);
            var connectionContext = CreateContext(connection, requests.Token);
            var queue = Channel.CreateBounded<byte[]>(new BoundedChannelOptions(_options.MaxConcurrentRequestsPerConnection + CommandReserve) {
                SingleReader = true,
                SingleWriter = true
            });
            var incoming = Channel.CreateBounded<byte[]>(new BoundedChannelOptions(_options.MaxConcurrentRequestsPerConnection + CommandReserve) {
                SingleReader = true,
                SingleWriter = true
            });
            var pings = Channel.CreateBounded<bool>(new BoundedChannelOptions(1) {
                SingleReader = true,
                SingleWriter = true,
                FullMode = BoundedChannelFullMode.DropWrite
            });
            foreach (var hook in hooks) {
                try {
                    await hook.OnOpenAsync(connectionContext);
                } catch {
                    Interlocked.Increment(ref server.Counters.HookErrors);
                    throw;
                }
            }

            admission = AdmitMessagesAsync(connection, incoming.Reader, queue.Writer, requestPlaces, requests);
            replies = ReplyToPingsAsync(connection, pings.Reader, requests);
            reader = ReceiveAsync(connection, incoming.Writer, pings.Writer, requests, reading.Token, lifetime.Drain.Token);
            try {
                // Messages are handled in arrival order; the reader cancels requests when it stops.
                while (await queue.Reader.WaitToReadAsync(dispatch.Token) && queue.Reader.TryPeek(out var data)) {
                    lifetime.Drain.Token.ThrowIfCancellationRequested();
                    dispatch.Token.ThrowIfCancellationRequested();
                    if (data.AsSpan().StartsWith(_auth) || data.AsSpan().SequenceEqual(_logout)) {
                        queue.Reader.TryRead(out _);
                        var command = ProcessCommandAsync(data, connection, requests.Token);
                        tasks.Add(command);
                        await command.WaitAsync(requests.Token);
                        tasks.Remove(command);
                    } else {
                        var input = await ReadMessageAsync(data, connection, requests.Token);
                        if (input is not null) {
                            tasks.RemoveAll(it => it.IsCompleted);
                            // The request keeps its queue place while waiting for a slot, so the queue bound stays exact.
                            if (tasks.Count >= _options.MaxConcurrentRequestsPerConnection) {
                                await Task.WhenAny(tasks).WaitAsync(dispatch.Token);
                                tasks.RemoveAll(it => it.IsCompleted);
                            }

                            lifetime.Drain.Token.ThrowIfCancellationRequested();
                            dispatch.Token.ThrowIfCancellationRequested();
                            tasks.Add(ProcessMessageAsync(input, connection, requests.Token));
                        }

                        queue.Reader.TryRead(out _);
                        requestPlaces.Release();
                    }
                }
            } catch (OperationCanceledException) when (lifetime.Drain.IsCancellationRequested && !requests.IsCancellationRequested) {
                // Keep the connection writable until every dispatched action has replied.
                await Task.WhenAll(tasks).WaitAsync(requests.Token);
            } catch (OperationCanceledException) when (requests.IsCancellationRequested && !cancellationToken.IsCancellationRequested) {
                // The reader stopped: the peer closed or the transport failed. Its outcome is observed below.
            }

            if (reader.IsCompleted) {
                await reader;
            }
        } catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested) {
            Log.Cancelled(logger, null);
        } catch (WebSocketException error) {
            Log.Closed(logger, error);
        } catch (Exception error) {
            Log.HandlerFailed(logger, error);
        } finally {
            try {
                if (requests is not null && requestPlaces is not null) {
                    if (admission is not null) {
                        tasks!.Add(admission);
                    }
                    if (replies is not null) {
                        tasks!.Add(replies);
                    }
                    await ShutdownAsync(connection, tasks!, requests, reader, requestPlaces, reading, lifetime.Force.Token);
                } else {
                    connection.Dispose();
                    requests?.Dispose();
                    requestPlaces?.Dispose();
                }
            } finally {
                server.Complete(connection.Id, lifetime);
            }
        }
    }

    private async Task ProcessCommandAsync(byte[] data, WebSocketConnection connection, CancellationToken cancellationToken) {
        try {
            if (data.AsSpan().StartsWith(_auth)) {
                var authenticated = await AuthenticateAsync(Encoding.UTF8.GetString(data.AsSpan(_auth.Length)), connection, cancellationToken);
                await connection.SendAsync(authenticated ? _authSuccess : _authFailed, cancellationToken);
            } else {
                await SetSessionAsync(connection, null, cancellationToken);
                await connection.SendAsync(_logoutSuccess, cancellationToken);
            }
        } catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested) {
            // Peer close cancels commands just like ordinary requests.
        }
    }

    // Admission and replies never block the only transport reader. A peer that outruns the bounded
    // intake is disconnected instead of moving backpressure into ManagedWebSocket's PONG processing.
    private async Task ReceiveAsync(
        WebSocketConnection connection,
        ChannelWriter<byte[]> incoming,
        ChannelWriter<bool> pings,
        CancellationTokenSource requests,
        CancellationToken cancellationToken,
        CancellationToken draining
    ) {
        try {
            while (connection.IsOpen && !cancellationToken.IsCancellationRequested) {
                var message = await connection.ReceiveMessageAsync(cancellationToken);
                if (message.CloseStatus.HasValue) {
                    return;
                }

                if (draining.IsCancellationRequested) {
                    continue;
                }
                if (message.Data.AsSpan().SequenceEqual(_ping)) {
                    pings.TryWrite(true);
                } else if (!incoming.TryWrite(message.Data)) {
                    Interlocked.Increment(ref server.Counters.QueueOverflows);
                    await connection.CloseOutputAsync(WebSocketCloseStatus.PolicyViolation, "Admission queue capacity exceeded", cancellationToken);
                    return;
                }
            }
        } finally {
            // Like the former single loop, a stopped reader ends dispatching and cancels running handlers.
            requests.Cancel();
            incoming.TryComplete();
            pings.TryComplete();
        }
    }

    private async Task AdmitMessagesAsync(WebSocketConnection connection, ChannelReader<byte[]> incoming, ChannelWriter<byte[]> queue, SemaphoreSlim requestPlaces, CancellationTokenSource requests) {
        try {
            await foreach (var data in incoming.ReadAllAsync(requests.Token)) {
                if (data.AsSpan().StartsWith(_auth) || data.AsSpan().SequenceEqual(_logout)) {
                    if (!queue.TryWrite(data)) {
                        Interlocked.Increment(ref server.Counters.QueueOverflows);
                        await connection.CloseOutputAsync(WebSocketCloseStatus.PolicyViolation, "Command queue capacity exceeded", requests.Token);
                        return;
                    }
                } else {
                    await EnqueueAsync(data, connection, queue, requestPlaces, requests.Token);
                }
            }
        } catch (OperationCanceledException) when (requests.IsCancellationRequested) {
            // The connection ended while waiting for admission or writing Busy.
        } finally {
            requests.Cancel();
        }
    }

    private async Task ReplyToPingsAsync(WebSocketConnection connection, ChannelReader<bool> pings, CancellationTokenSource requests) {
        try {
            await foreach (var _ in pings.ReadAllAsync(requests.Token)) {
                await connection.SendAsync(_pong, requests.Token);
            }
        } catch (OperationCanceledException) when (requests.IsCancellationRequested) {
            // Closing cancels the pending PONG write without blocking reception.
        } finally {
            requests.Cancel();
        }
    }

    private async Task EnqueueAsync(byte[] data, IWebSocketConnection connection, ChannelWriter<byte[]> queue, SemaphoreSlim requestPlaces, CancellationToken cancellationToken) {
        if (requestPlaces.Wait(0)) {
            if (queue.TryWrite(data)) {
                return;
            }
            requestPlaces.Release();
        }

        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(cancellationToken);
        timeout.CancelAfter(_options.RequestQueueTimeout);
        try {
            await requestPlaces.WaitAsync(timeout.Token);
            try {
                await queue.WriteAsync(data, timeout.Token);
            } catch {
                requestPlaces.Release();
                throw;
            }
        } catch (OperationCanceledException) when (!cancellationToken.IsCancellationRequested) {
            var input = await ReadMessageAsync(data, connection, cancellationToken);
            if (input is not null) {
                Interlocked.Increment(ref server.Counters.Busy);
                await new ErrorResponse(_options.BusyError).WriteResultAsync(new ResponseContext(connection, input.Id, _options), cancellationToken);
            }
        }
    }

    internal async Task<InputMessage?> ReadMessageAsync(
        byte[] bytes,
        IWebSocketConnection connection,
        CancellationToken cancellationToken
    ) {
        InputMessage? message;
        try {
            message = JsonSerializer.Deserialize<InputMessage>(bytes, _options.JsonOptions);
            if (message is null || string.IsNullOrWhiteSpace(message.Id) || DarkWsProtocol.IsReservedRequestId(message.Id) || string.IsNullOrWhiteSpace(message.Action)) {
                throw new JsonException("Request id and action are required");
            }

            return message;
        } catch (JsonException error) {
            Interlocked.Increment(ref server.Counters.Malformed);
            Log.InvalidRequest(logger, error);
            var requestId = TryReadRequestId(bytes);
            if (requestId is not null) {
                await new ErrorResponse(_options.InvalidRequestError)
                    .WriteResultAsync(new ResponseContext(connection, DarkWsProtocol.IsReservedRequestId(requestId) ? string.Empty : requestId, _options), cancellationToken);
            }

            return null;
        }
    }

    internal Task ProcessMessageAsync(InputMessage message, IWebSocketConnection connection, CancellationToken cancellationToken) {
        // Capture before scheduling, so later auth:/logout commands cannot change this action's session.
        var session = connection.Session;
        return _options.RunActionsOnThreadPool
            ? Task.Run(() => ProcessMessageCoreAsync(message, connection, session, cancellationToken))
            : ProcessMessageCoreAsync(message, connection, session, cancellationToken);
    }

    private enum RequestOutcome { Failed, Rejected, Completed }

    private async Task ProcessMessageCoreAsync(InputMessage message, IWebSocketConnection connection, IDarkWsSession? session, CancellationToken cancellationToken) {
        var response = new ResponseContext(connection, message.Id, _options);
        var counters = server.Counters;
        var started = Stopwatch.GetTimestamp();
        Interlocked.Increment(ref counters.Requests);
        Interlocked.Increment(ref counters.ActiveRequests);
        var outcome = RequestOutcome.Failed;
        try {
            cancellationToken.ThrowIfCancellationRequested();
            try {
                // The result is written inside the message scope, so deferred data can still use scoped services.
                await using var scope = connection.HttpContext.RequestServices.CreateAsyncScope();
                var result = await HandleMessageAsync(message, connection, session, scope.ServiceProvider, cancellationToken);
                cancellationToken.ThrowIfCancellationRequested();
                await result.WriteResultAsync(response, cancellationToken);
                outcome = result switch {
                    IErrorResponse rejection when rejection.Error == _options.RequestFailedError => RequestOutcome.Failed,
                    IErrorResponse => RequestOutcome.Rejected,
                    _ => RequestOutcome.Completed
                };
            } catch (Exception error) when (!response.HasStarted && !cancellationToken.IsCancellationRequested) {
                // Nothing was sent yet, so the stable error cannot duplicate or follow a partial result.
                Log.ResponseFailed(logger, message.Id, error);
                await new ErrorResponse(_options.RequestFailedError).WriteResultAsync(response, cancellationToken);
            }
        } catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested) {
            Log.RequestCancelled(logger, message.Id, null);
        } catch (WebSocketException error) {
            Log.ResponseClosed(logger, message.Id, error);
        } catch (Exception error) {
            Log.ResponseFailed(logger, message.Id, error);
        } finally {
            Interlocked.Decrement(ref counters.ActiveRequests);
            Interlocked.Add(ref counters.RequestDuration, Stopwatch.GetElapsedTime(started).Ticks);
            if (cancellationToken.IsCancellationRequested) {
                Interlocked.Increment(ref counters.Canceled);
            } else if (outcome == RequestOutcome.Completed) {
                Interlocked.Increment(ref counters.Completed);
            } else if (outcome == RequestOutcome.Rejected) {
                Interlocked.Increment(ref counters.Rejected);
            } else {
                Interlocked.Increment(ref counters.Failed);
            }
        }
    }

    private async Task<IResponse> HandleMessageAsync(
        InputMessage message,
        IWebSocketConnection connection,
        IDarkWsSession? session,
        IServiceProvider services,
        CancellationToken cancellationToken
    ) {
        var action = actions.TryGet(message.Action, out var found) ? found : null;
        var request = new DarkWsRequestContext(message.Id, message.Action, action?.Action, message.Payload, session, services, cancellationToken);
        var started = Stopwatch.GetTimestamp();
        try {
            Func<ValueTask<IResponse>> invoke = () => ExecuteAsync(request, action, connection);
            foreach (var filter in services.GetServices<IDarkWsRequestFilter>().Reverse()) {
                var next = invoke;
                invoke = () => filter.InvokeAsync(request, next);
            }

            var result = await invoke() ?? throw new InvalidOperationException($"Action {message.Action} returned no response");
            if (logger.IsEnabled(LogLevel.Debug)) {
                Log.Completed(logger, message.Action, (long)Stopwatch.GetElapsedTime(started).TotalMilliseconds, null);
            }

            return result;
        } catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested) {
            throw;
        } catch (DarkWsException error) {
            if (logger.IsEnabled(LogLevel.Debug)) {
                Log.ControlledError(logger, message.Action, (long)Stopwatch.GetElapsedTime(started).TotalMilliseconds, error);
            }

            return error.GetResponse();
        } catch (Exception error) {
            if (logger.IsEnabled(LogLevel.Error)) {
                Log.ActionFailed(logger, message.Action, (long)Stopwatch.GetElapsedTime(started).TotalMilliseconds, error);
            }

            return new ErrorResponse(_options.RequestFailedError);
        }
    }

    // The innermost request stage: every outcome a request filter observes as a response or an exception.
    private async ValueTask<IResponse> ExecuteAsync(DarkWsRequestContext request, ActionDescriptorBase? action, IWebSocketConnection connection) {
        if (action is null) {
            return new ErrorResponse(_options.InvalidActionError);
        }

        // The action keeps the session it was authorized with, even if auth:/logout arrives meanwhile.
        var session = request.Session;
        if (!action.AllowAnonymous && session?.User.Identity?.IsAuthenticated != true) {
            return new ErrorResponse(_options.AuthorizationRequiredError);
        }

        object? parameter;
        try {
            parameter = action.DeserializeParameter(request.RawPayload, _options.JsonOptions, _options.AllowNullPayloads);
        } catch (Exception error) when (error is JsonException or NotSupportedException) {
            Log.InvalidPayload(logger, request.ActionName, error);
            return new ErrorResponse(_options.InvalidRequestError);
        }

        var services = request.Services;
        var cancellationToken = request.CancellationToken;
        var context = services.GetRequiredService<DarkWsContextAccessor>();
        context.Initialize(connection, cancellationToken, session, services, Broadcaster, action.Action);

        foreach (var initializer in services.GetServices<IDarkWsScopeInitializer>()) {
            await initializer.InitializeAsync(services, context, cancellationToken);
        }

        var filterContext = new DarkWsActionContext(request, action.Action, parameter);

        async ValueTask<IResponse> InvokeHandlerAsync() {
            var handler = (HandlerBase)services.GetRequiredService(action.HandlerType);
            handler.Initialize(context);
            return await action.InvokeAsync(handler, parameter, cancellationToken)
                ?? throw new InvalidOperationException($"Action {request.ActionName} returned no response");
        }

        Func<ValueTask<IResponse>> invoke = InvokeHandlerAsync;
        foreach (var filter in services.GetServices<IDarkWsActionFilter>().Reverse()) {
            var next = invoke;
            invoke = () => filter.InvokeAsync(filterContext, next);
        }

        return await invoke() ?? throw new InvalidOperationException($"Action {request.ActionName} returned no response");
    }

    private async Task<bool> AuthenticateAsync(
        string? token,
        WebSocketConnection connection,
        CancellationToken cancellationToken
    ) {
        IDarkWsSession? session = null;
        try {
            if (!string.IsNullOrWhiteSpace(token)) {
                // A fresh scope per auth: command, so scoped dependencies such as a DbContext do not live for the connection.
                await using var scope = connection.HttpContext.RequestServices.CreateAsyncScope();
                session = await scope.ServiceProvider.GetRequiredService<IDarkWsAuthenticator>()
                    .AuthenticateAsync(connection.HttpContext, token, cancellationToken);
            }
        } catch (OperationCanceledException) when (cancellationToken.IsCancellationRequested) {
            throw;
        } catch (Exception error) {
            Interlocked.Increment(ref server.Counters.AuthenticationErrors);
            Log.AuthenticationFailed(logger, error);
        }

        cancellationToken.ThrowIfCancellationRequested();
        if (session is null) {
            Interlocked.Increment(ref server.Counters.AuthenticationRejections);
        }
        if (session is not null || !_options.KeepSessionOnFailedAuthentication) {
            await SetSessionAsync(connection, session, cancellationToken);
        } else {
            // A rejecting authenticator may have changed HttpContext.User; restore the retained identity.
            connection.HttpContext.User = connection.Session?.User ?? new ClaimsPrincipal(new ClaimsIdentity());
        }
        return session is not null;
    }

    private async Task SetSessionAsync(WebSocketConnection connection, IDarkWsSession? session, CancellationToken cancellationToken) {
        cancellationToken.ThrowIfCancellationRequested();
        var previousSession = connection.Session;
        storage.SetSession(connection, session);
        connection.HttpContext.User = session?.User ?? new ClaimsPrincipal(new ClaimsIdentity());
        var context = CreateContext(connection, cancellationToken);
        foreach (var hook in hooks) {
            cancellationToken.ThrowIfCancellationRequested();
            try {
                await hook.OnAuthenticatedAsync(context, previousSession);
            } catch {
                Interlocked.Increment(ref server.Counters.HookErrors);
                throw;
            }
        }
    }

    private async Task ShutdownAsync(
        WebSocketConnection connection,
        List<Task> tasks,
        CancellationTokenSource requests,
        Task? reader,
        SemaphoreSlim requestPlaces,
        CancellationTokenSource reading,
        CancellationToken force
    ) {
        // Close first, so a ConnectionStorage.Add racing with removal sees a closed connection and ignores it.
        connection.BeginClosing();
        storage.Remove(connection);
        using var timeout = CancellationTokenSource.CreateLinkedTokenSource(force);
        timeout.CancelAfter(_options.ShutdownTimeout);
        tasks.Add(requests.CancelAsync());
        try {
            await Task.WhenAll(tasks).WaitAsync(timeout.Token);
        } catch (OperationCanceledException) {
            Log.ShutdownTimeout(logger, null);
        } catch (Exception error) {
            Log.ShutdownFailed(logger, error);
        }

        // The request token is already cancelled; close hooks get the shutdown deadline instead.
        var context = CreateContext(connection, timeout.Token);
        foreach (var hook in hooks) {
            try {
                var closing = hook.OnCloseAsync(context);
                tasks.Add(closing);
                await closing.WaitAsync(timeout.Token);
            } catch (Exception error) {
                Interlocked.Increment(ref server.Counters.HookErrors);
                Log.CloseHookFailed(logger, error);
            }
        }

        try {
            var close = connection.CloseAsync(timeout.Token);
            tasks.Add(close);
            await close.WaitAsync(timeout.Token);
        } catch (Exception error) {
            Log.CloseFailed(logger, error);
            connection.WebSocket.Abort();
        }

        if (reader is not null) {
            try {
                if (connection.WebSocket.State is WebSocketState.Closed or WebSocketState.Aborted) {
                    await reading.CancelAsync();
                }
                // Admission may initiate close while the transport reader awaits the peer's close frame.
                await reader.WaitAsync(timeout.Token);
            } catch (OperationCanceledException) when (timeout.IsCancellationRequested) {
                connection.WebSocket.Abort();
            } catch (Exception error) {
                Log.Closed(logger, error);
            }

            tasks.Add(reader);
        }

        _ = DisposeWhenCompletedAsync(Task.WhenAll(tasks), connection, requests, requestPlaces);
    }

    private async Task DisposeWhenCompletedAsync(Task tasks, WebSocketConnection connection, CancellationTokenSource requests, SemaphoreSlim requestPlaces) {
        try {
            await tasks;
        } catch (Exception error) {
            Log.CleanupFailed(logger, error);
        } finally {
            try {
                connection.Dispose();
            } catch (Exception error) {
                Log.DisposalFailed(logger, error);
            } finally {
                requestPlaces.Dispose();
                requests.Dispose();
            }
        }
    }

    private DarkWsContextAccessor CreateContext(
        IWebSocketConnection connection,
        CancellationToken cancellationToken
    ) {
        var context = new DarkWsContextAccessor();
        context.Initialize(connection, cancellationToken, connection.Session, connection.HttpContext.RequestServices, Broadcaster);
        return context;
    }

    private static string? TryReadRequestId(byte[] bytes) {
        try {
            using var document = JsonDocument.Parse(bytes);
            return document.RootElement.TryGetProperty("id", out var id) ? id.GetString() : null;
        } catch (Exception error) when (error is JsonException or InvalidOperationException) {
            return null;
        }
    }

    private static class Log {
        public static readonly Action<ILogger, Exception?> Cancelled =
            LoggerMessage.Define(LogLevel.Debug, new EventId(1, nameof(Cancelled)), "WebSocket operation cancelled");

        public static readonly Action<ILogger, Exception?> Closed =
            LoggerMessage.Define(LogLevel.Debug, new EventId(2, nameof(Closed)), "WebSocket closed");

        public static readonly Action<ILogger, Exception?> HandlerFailed =
            LoggerMessage.Define(LogLevel.Warning, new EventId(3, nameof(HandlerFailed)), "WebSocket handler failed");

        public static readonly Action<ILogger, Exception?> InvalidRequest =
            LoggerMessage.Define(LogLevel.Debug, new EventId(4, nameof(InvalidRequest)), "Invalid WebSocket request");

        public static readonly Action<ILogger, string, Exception?> RequestCancelled =
            LoggerMessage.Define<string>(LogLevel.Debug, new EventId(5, nameof(RequestCancelled)), "Request {RequestId} cancelled during connection shutdown");

        public static readonly Action<ILogger, string, Exception?> ResponseClosed =
            LoggerMessage.Define<string>(LogLevel.Debug, new EventId(6, nameof(ResponseClosed)), "Connection closed while responding to {RequestId}");

        public static readonly Action<ILogger, string, Exception?> ResponseFailed =
            LoggerMessage.Define<string>(LogLevel.Warning, new EventId(7, nameof(ResponseFailed)), "Cannot process or send response for {RequestId}");

        public static readonly Action<ILogger, string, Exception?> InvalidPayload =
            LoggerMessage.Define<string>(LogLevel.Debug, new EventId(8, nameof(InvalidPayload)), "Invalid payload for {Action}");

        public static readonly Action<ILogger, string, long, Exception?> Completed =
            LoggerMessage.Define<string, long>(LogLevel.Debug, new EventId(9, nameof(Completed)), "{Action} completed in {Duration}ms");

        public static readonly Action<ILogger, string, long, Exception?> ControlledError =
            LoggerMessage.Define<string, long>(LogLevel.Debug, new EventId(10, nameof(ControlledError)), "{Action} returned an error in {Duration}ms");

        public static readonly Action<ILogger, string, long, Exception?> ActionFailed =
            LoggerMessage.Define<string, long>(LogLevel.Error, new EventId(11, nameof(ActionFailed)), "{Action} failed in {Duration}ms");

        // Only a throwing authenticator gets here; a rejected token is a null session and is not logged.
        public static readonly Action<ILogger, Exception?> AuthenticationFailed =
            LoggerMessage.Define(LogLevel.Error, new EventId(12, nameof(AuthenticationFailed)), "Re-authentication failed");

        public static readonly Action<ILogger, Exception?> ShutdownTimeout =
            LoggerMessage.Define(LogLevel.Warning, new EventId(13, nameof(ShutdownTimeout)), "WebSocket tasks did not finish before shutdown timeout");

        public static readonly Action<ILogger, Exception?> ShutdownFailed =
            LoggerMessage.Define(LogLevel.Warning, new EventId(14, nameof(ShutdownFailed)), "WebSocket task failed during shutdown");

        public static readonly Action<ILogger, Exception?> CloseHookFailed =
            LoggerMessage.Define(LogLevel.Warning, new EventId(15, nameof(CloseHookFailed)), "WebSocket close hook failed");

        public static readonly Action<ILogger, Exception?> CloseFailed =
            LoggerMessage.Define(LogLevel.Debug, new EventId(16, nameof(CloseFailed)), "WebSocket graceful close failed");

        public static readonly Action<ILogger, Exception?> CleanupFailed =
            LoggerMessage.Define(LogLevel.Debug, new EventId(17, nameof(CleanupFailed)), "Connection cleanup observed a completed task failure");

        public static readonly Action<ILogger, Exception?> DisposalFailed =
            LoggerMessage.Define(LogLevel.Warning, new EventId(18, nameof(DisposalFailed)), "Connection resource disposal failed");
    }
}
