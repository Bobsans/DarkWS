using DarkWS.Abstractions;
using Microsoft.Extensions.Options;

namespace DarkWS;

/// <summary>Controls local WebSocket admission, graceful shutdown, and diagnostics. Resolve via dependency injection.</summary>
public sealed class DarkWsServer {
    private readonly object _gate = new();
    private readonly Dictionary<string, Lifetime> _sockets = new(StringComparer.Ordinal);
    private readonly AsyncLocal<Lifetime?> _current = new();
    private readonly CancellationTokenSource _stopping = new();
    private readonly TimeSpan _timeout;
    private readonly IDarkWsBackplane _backplane;
    private readonly ConnectionStorage _storage;
    private Task? _shutdown;
    private readonly HashSet<Upgrade> _upgrades = [];

    internal DarkWsServer(IOptions<DarkWsOptions> options, IDarkWsBackplane backplane, ConnectionStorage storage) {
        _storage = storage;
        _timeout = options.Value.ShutdownTimeout;
        _backplane = backplane;
    }

    internal ServerCounters Counters { get; } = new();
    internal CancellationToken Stopping => _stopping.Token;

    /// <summary>Returns server counters without resetting them.</summary>
    public DarkWsServerStats Stats() => Counters.Read();

    /// <summary>Captures a revision for an authenticated local socket. Pass the admitted session from an action.</summary>
    public DarkWsSessionSnapshot? CaptureSession(string id, IDarkWsSession? expected = null) =>
        _storage.CaptureSession(id, expected);

    // Shutdown must also wait for in-flight upgrade authenticators to observe cancellation.
    internal sealed class Upgrade(DarkWsServer server) : IDisposable {
        internal readonly TaskCompletionSource Done = new(TaskCreationOptions.RunContinuationsAsynchronously);

        public void Dispose() {
            lock (server._gate) {
                server._upgrades.Remove(this);
                Done.TrySetResult();
            }
        }
    }

    internal Upgrade? BeginUpgrade() {
        lock (_gate) {
            if (_shutdown is not null) {
                return null;
            }
            var lease = new Upgrade(this);
            _upgrades.Add(lease);
            return lease;
        }
    }

    internal bool CanPublish => !Stopping.IsCancellationRequested || _current.Value is { Done.Task.IsCompleted: false };

    internal sealed class Lifetime(WebSocketConnection connection) {
        internal readonly CancellationTokenSource Drain = new();
        internal readonly CancellationTokenSource Force = new();
        internal readonly TaskCompletionSource Done = new(TaskCreationOptions.RunContinuationsAsynchronously);

        internal void Abort() {
            if (Done.Task.IsCompleted) {
                return;
            }
            _ = Force.CancelAsync();
            try {
                connection.Abort();
            } catch (ObjectDisposedException) {
                // Cleanup won the race.
            }
        }
    }

    internal Lifetime? Register(WebSocketConnection connection) {
        lock (_gate) {
            if (_shutdown is not null) {
                return null;
            }
            var lifetime = new Lifetime(connection);
            _sockets.Add(connection.Id, lifetime);
            _current.Value = lifetime;
            Interlocked.Increment(ref Counters.ConnectionsOpened);
            Interlocked.Increment(ref Counters.ActiveConnections);
            return lifetime;
        }
    }

    internal void Complete(string id, Lifetime lifetime) {
        lock (_gate) {
            _current.Value = null;
            _sockets.Remove(id);
            Interlocked.Increment(ref Counters.ConnectionsClosed);
            Interlocked.Decrement(ref Counters.ActiveConnections);
            lifetime.Done.TrySetResult();
        }
    }

    /// <summary>Stops admission on one socket and waits for replies. From its own callback only initiates the close.</summary>
    public async Task CloseConnectionAsync(string id, CancellationToken cancellationToken = default) {
        Lifetime? lifetime;
        lock (_gate) {
            if (!_sockets.TryGetValue(id, out lifetime)) {
                return;
            }
        }
        _ = lifetime.Drain.CancelAsync();
        if (_current.Value == lifetime) {
            return;
        }
        try {
            await lifetime.Done.Task.WaitAsync(_timeout, cancellationToken);
        } catch (TimeoutException) {
            Interlocked.Increment(ref Counters.ShutdownTimeouts);
            lifetime.Abort();
            throw;
        } catch (OperationCanceledException) {
            lifetime.Abort();
            throw;
        }
    }

    /// <summary>Immediately aborts all local sockets and stops accepting upgrades.</summary>
    public void Close() {
        _ = ShutdownAsync();
        AbortRemaining();
    }

    private void AbortRemaining() {
        Lifetime[] active;
        lock (_gate) {
            active = _sockets.Values.ToArray();
        }
        foreach (var socket in active) {
            socket.Abort();
        }
    }

    /// <summary>Stops admission, drains dispatched requests, closes connections and unsubscribes. Call outside handlers.</summary>
    public Task ShutdownAsync(CancellationToken cancellationToken = default) {
        Task stopped;
        lock (_gate) {
            _shutdown ??= StopAsync(_sockets.Values.ToArray(), _upgrades.Select(item => item.Done.Task).ToArray());
            stopped = _shutdown;
        }
        return cancellationToken.CanBeCanceled ? WaitForStopAsync(stopped, cancellationToken) : stopped;
    }

    private async Task WaitForStopAsync(Task stopped, CancellationToken token) {
        using var cancel = token.Register(AbortRemaining);
        await stopped.WaitAsync(token);
    }

    private async Task StopAsync(Lifetime[] active, Task[] upgrades) {
        using var deadline = new CancellationTokenSource(_timeout);
        _ = _stopping.CancelAsync();
        foreach (var socket in active) {
            _ = socket.Drain.CancelAsync();
        }
        // Never run application callbacks or a custom transport under the registry lock.
        await Task.Yield();
        try {
            await Task.WhenAll(active.Select(socket => socket.Done.Task).Concat(upgrades)).WaitAsync(deadline.Token);
        } catch (OperationCanceledException) {
            Interlocked.Increment(ref Counters.ShutdownTimeouts);
            AbortRemaining();
            throw new TimeoutException("DarkWS shutdown deadline expired");
        } finally {
            var unsubscribe = _backplane.UnsubscribeAsync(CancellationToken.None).AsTask();
            if (!deadline.IsCancellationRequested) {
                await unsubscribe.WaitAsync(deadline.Token);
            }
        }
    }
}
