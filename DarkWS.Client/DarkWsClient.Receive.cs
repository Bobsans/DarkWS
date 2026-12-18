using System.Net.WebSockets;
using System.Text;
using System.Text.Json;

namespace DarkWS.Client;

public sealed partial class DarkWsClient {
    private static readonly UTF8Encoding _strictUtf8 = new(false, true);

    private async Task ReceiveAsync(Connection connection) {
        try {
            await ReadMessagesAsync(connection).ConfigureAwait(false);
        } catch (Exception exception) when (!connection.Token.IsCancellationRequested) {
            // No reply can arrive anymore: fail waiters now, not at their timeouts. A dropped socket also cancels
            // connect-time authentication. Wire and capacity errors keep the token so the cycle still classifies
            // them as terminal and sends the close status.
            var failure = connection.Failure ?? SafeFailure(exception);
            if (failure is DarkWsProtocolException or DarkWsClientLimitException) {
                connection.FailRequests(failure);
            } else {
                connection.Fail(failure);
            }

            throw;
        }
    }

    private async Task ReadMessagesAsync(Connection connection) {
        var buffer = new byte[Math.Min(8192, _options.MaxMessageSizeBytes)];
        while (!connection.Token.IsCancellationRequested) {
            using var message = new MemoryStream();
            ValueWebSocketReceiveResult result;
            do {
                try {
                    result = await connection.Socket.ReceiveAsync(buffer.AsMemory(), connection.Token).ConfigureAwait(false);
                } catch (WebSocketException exception) when (exception.WebSocketErrorCode == WebSocketError.Faulted) {
                    // ManagedWebSocket validates text and frame structure before returning bytes.
                    // It has already sent the corresponding protocol close frame.
                    throw new DarkWsProtocolException("The WebSocket transport rejected an invalid message.");
                }

                if (result.MessageType == WebSocketMessageType.Close) {
                    connection.PeerClosed.TrySetResult(true);
                    throw Closed(connection.Socket);
                }

                connection.RecordActivity();

                if (result.MessageType != WebSocketMessageType.Text) {
                    throw new DarkWsProtocolException("Binary messages are not supported.", WebSocketCloseStatus.InvalidMessageType);
                }

                if (message.Length + result.Count > _options.MaxMessageSizeBytes) {
                    throw new DarkWsProtocolException("The incoming message size limit was exceeded.", WebSocketCloseStatus.MessageTooBig);
                }

                message.Write(buffer, 0, result.Count);
            } while (!result.EndOfMessage);

            string text;
            try {
                text = _strictUtf8.GetString(message.GetBuffer(), 0, (int)message.Length);
            } catch (DecoderFallbackException) {
                throw new DarkWsProtocolException("The message is not valid UTF-8.", WebSocketCloseStatus.InvalidPayloadData);
            }

            if (!_options.RequirePong || text == "pong") {
                Volatile.Read(ref connection.Pong)?.TrySetResult(true);
            }

            if (text == "pong") {
                continue;
            }

            if (text is "auth:success" or "auth:failed" or "logout:success") {
                var control = Volatile.Read(ref connection.Control);
                if (control is not null && text.StartsWith(control.Action + ":", StringComparison.Ordinal)) {
                    if (text == "auth:failed") {
                        control.Completion.TrySetException(new DarkWsResponseException(text, null, string.Empty, control.Action));
                    } else {
                        if (text == "auth:success") {
                            connection.Authenticating = false;
                        }

                        control.Completion.TrySetResult(null);
                    }
                }

                continue;
            }

            try {
                using var document = JsonDocument.Parse(text);
                var root = document.RootElement;
                if (root.ValueKind != JsonValueKind.Object || !root.TryGetProperty("id", out var idElement) || idElement.ValueKind != JsonValueKind.String) {
                    throw new DarkWsProtocolException("The response must contain a string id.");
                }

                var id = idElement.GetString()!;
                if (id == "@auth") {
                    continue;
                }

                if (root.TryGetProperty("error", out var error) && error.ValueKind != JsonValueKind.String) {
                    var failure = new DarkWsProtocolException("The response error must be a string.");
                    if (_options.StrictProtocol) {
                        throw failure;
                    }

                    if (connection.Pending.TryRemove(id, out var invalid)) {
                        invalid.Completion.TrySetException(failure);
                    }

                    continue;
                }

                JsonElement? data = root.TryGetProperty("data", out var dataElement) ? dataElement.Clone() : null;
                if (id == "@") {
                    if (error.ValueKind != JsonValueKind.Undefined || !root.TryGetProperty("action", out var action) || action.ValueKind != JsonValueKind.String || string.IsNullOrWhiteSpace(action.GetString())) {
                        throw new DarkWsProtocolException("The broadcast must contain an action.");
                    }

                    EnqueueNotification(connection, action.GetString()!, data);
                } else if (connection.Pending.TryRemove(id, out var pending)) {
                    if (error.ValueKind == JsonValueKind.String) {
                        pending.Completion.TrySetException(new DarkWsResponseException(error.GetString()!, data, id, pending.Action));
                    } else {
                        pending.Completion.TrySetResult(data);
                    }
                }
            } catch (DarkWsProtocolException) when (!_options.StrictProtocol) {
                // Ignore malformed text envelopes in compatibility mode.
            } catch (JsonException) {
                if (_options.StrictProtocol) {
                    throw new DarkWsProtocolException("The message is not valid JSON.");
                }
            }
        }
    }

    private async Task HeartbeatAsync(Connection connection) {
        try {
            while (true) {
                var remaining = _options.PingInterval - connection.IdleTime;
                if (remaining > TimeSpan.Zero) {
                    await Task.Delay(TimeSpan.FromMilliseconds(Math.Ceiling(remaining.TotalMilliseconds)), connection.Token).ConfigureAwait(false);
                    continue;
                }

                var pong = NewCompletion<bool>();
                Volatile.Write(ref connection.Pong, pong);
                if (!await SendAsync(connection, "ping"u8.ToArray(), connection.Token, onlyWhenIdle: true).ConfigureAwait(false)) {
                    Volatile.Write(ref connection.Pong, null);
                    continue;
                }
                try {
                    if (_options.PongTimeout != Timeout.InfiniteTimeSpan) {
                        await pong.Task.WaitAsync(_options.PongTimeout, connection.Token).ConfigureAwait(false);
                    }
                } catch (TimeoutException) {
                    throw new DarkWsConnectionException("The server did not acknowledge the heartbeat.");
                }

                Volatile.Write(ref connection.Pong, null);
            }
        } catch (Exception exception) {
            if (!connection.Token.IsCancellationRequested) {
                connection.Fail(SafeFailure(exception));
            }

            throw;
        }
    }

    /// <inheritdoc />
    public IDisposable On(string action, Action handler) {
        ArgumentNullException.ThrowIfNull(handler);
        return Subscribe(action, (_, _) => {
            handler();
            return Task.CompletedTask;
        });
    }

    /// <inheritdoc />
    public IDisposable On<T>(string action, Action<T> handler) {
        ArgumentNullException.ThrowIfNull(handler);
        return OnAsync<T>(action, (data, _) => {
            handler(data);
            return Task.CompletedTask;
        });
    }

    /// <inheritdoc />
    public IDisposable OnAsync<T>(string action, Func<T, CancellationToken, Task> handler) {
        ArgumentNullException.ThrowIfNull(handler);
        return Subscribe(action, (data, token) => {
            if (!data.HasValue) {
                throw new JsonException("The typed notification has no data field.");
            }

            return handler(data.Value.Deserialize<T>(_options.JsonOptions)!, token);
        });
    }

    private IDisposable Subscribe(string action, Func<JsonElement?, CancellationToken, Task> handler) {
        ArgumentException.ThrowIfNullOrWhiteSpace(action);
        lock (_sync) {
            ThrowIfDisposed();
            var subscription = new Subscription(this, action, handler);
            _subscriptions.Add(subscription);
            return subscription;
        }
    }

    private void EnqueueNotification(Connection connection, string action, JsonElement? data) {
        lock (_sync) {
            if (_state == DarkWsClientState.Disposed || connection.Authenticating || connection.Token.IsCancellationRequested) {
                return;
            }

            Interlocked.Increment(ref _notifications);
            if (_options.OnMessage is { } observer) {
                ObserveTraffic(() => observer(action, data));
            }

            foreach (var subscription in _subscriptions.Where(item => item.Action == action).ToArray()) {
                if (!subscription.Enqueue(connection, data)) {
                    Interlocked.Increment(ref _subscriptionOverflows);
                    subscription.Dispose();
                    ReportError(new DarkWsClientLimitException("Subscription queue is full for " + action));
                }
            }
        }
    }

    // Called under _sync so queued transitions preserve lifecycle order.
    private void ChangeState(DarkWsClientState state, Exception? reason = null) {
        if (_state == state) {
            return;
        }

        var change = new DarkWsStateChangedEventArgs(_state, state, reason);
        if (state == DarkWsClientState.Connected) {
            Interlocked.Increment(ref _connections);
            if (_state == DarkWsClientState.Reconnecting) {
                Interlocked.Increment(ref _reconnections);
            }
        }

        _state = state;
        if (_options.Logger is not null) {
            QueueEvent(() => Log("darkws.client.state", state.ToString()));
        }
        var handlers = StateChanged;
        if (handlers is not null) {
            QueueEvent(() => {
                foreach (var @delegate in handlers.GetInvocationList()) {
                    var handler = (EventHandler<DarkWsStateChangedEventArgs>)@delegate;
                    try {
                        handler(this, change);
                    } catch (Exception exception) {
                        ReportError(exception);
                    }
                }
            });
        }
    }

    private void ReportError(Exception exception) {
        Interlocked.Increment(ref _backgroundErrors);
        var handlers = Error;
        if (handlers is null && _options.Logger is null) {
            return;
        }

        // Failing subscribers can outpace a slow Error handler; beyond the notification capacity new errors are
        // dropped instead of growing the event queue. StateChanged events are never dropped.
        if (Interlocked.Increment(ref _queuedErrors) > _options.NotificationQueueCapacity) {
            Interlocked.Decrement(ref _queuedErrors);
            Interlocked.Increment(ref _droppedErrors);
            return;
        }

        QueueEvent(() => {
            Interlocked.Decrement(ref _queuedErrors);
            Log("darkws.client.error", exception.GetType().Name);
            if (handlers is null) {
                return;
            }

            foreach (var @delegate in handlers.GetInvocationList()) {
                var handler = (EventHandler<DarkWsClientErrorEventArgs>)@delegate;
                try {
                    handler(this, new DarkWsClientErrorEventArgs(exception));
                } catch {
                    /* Error observers cannot recursively report their own failures. */
                }
            }
        });
    }

    private void QueueEvent(Action callback) {
        lock (_sync) {
            if (_events.Writer.TryWrite(callback)) {
                _eventTask ??= Task.Run(async () => {
                    await foreach (var action in _events.Reader.ReadAllAsync().ConfigureAwait(false)) {
                        action();
                    }
                });
            }
        }
    }

    private sealed class Subscription(DarkWsClient owner, string action, Func<JsonElement?, CancellationToken, Task> handler) : IDisposable {
        internal readonly string Action = action;
        private readonly Queue<(Connection Connection, JsonElement? Data)> _queue = new();
        private readonly CancellationTokenSource _stop = new();
        private bool _running;

        // The owner lock protects queue admission, disposal and worker handoff.
        internal bool Enqueue(Connection connection, JsonElement? data) {
            if (_queue.Count >= owner._options.NotificationQueueCapacity) {
                return false;
            }

            _queue.Enqueue((connection, data));
            if (!_running) {
                _running = true;
                _ = Task.Run(DispatchAsync);
            }

            return true;
        }

        internal void ClearPending() => _queue.Clear();

        private async Task DispatchAsync() {
            while (true) {
                (Connection Connection, JsonElement? Data) item;
                lock (owner._sync) {
                    if (!_queue.TryDequeue(out item)) {
                        _running = false;
                        return;
                    }
                }

                using var lifetime = CancellationTokenSource.CreateLinkedTokenSource(item.Connection.Token, _stop.Token);
                try {
                    lifetime.Token.ThrowIfCancellationRequested();
                    var invocation = handler(item.Data, lifetime.Token);
                    Observe(invocation);
                    await invocation.WaitAsync(lifetime.Token).ConfigureAwait(false);
                } catch (OperationCanceledException) when (lifetime.IsCancellationRequested) { } catch (Exception exception) {
                    owner.ReportError(exception);
                }
            }
        }

        public void Dispose() {
            lock (owner._sync) {
                if (owner._subscriptions.Remove(this)) {
                    ClearPending();
                    Observe(_stop.CancelAsync());
                }
            }
        }
    }
}
