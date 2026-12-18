using DarkWS.Abstractions;

namespace DarkWS;

/// <summary>A session revision that can be used once to replace group membership.</summary>
public sealed class DarkWsSessionSnapshot {
    private readonly Func<IDarkWsSession, bool> _refresh;

    internal DarkWsSessionSnapshot(IDarkWsSession session, Func<IDarkWsSession, bool> refresh) {
        Session = session;
        _refresh = refresh;
    }

    /// <summary>Session at capture time. Treat it as immutable.</summary>
    public IDarkWsSession Session { get; }

    /// <summary>Installs a copy with new groups, retaining session type, id and principal. A stale revision returns false.</summary>
    public bool TryRefresh(IDarkWsSession replacement) {
        ArgumentNullException.ThrowIfNull(replacement);
        return _refresh(replacement);
    }
}
