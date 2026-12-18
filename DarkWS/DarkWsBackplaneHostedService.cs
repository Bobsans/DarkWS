using DarkWS.Abstractions;
using Microsoft.Extensions.Hosting;

namespace DarkWS;

internal sealed class DarkWsBackplaneHostedService(
    IDarkWsBackplane backplane,
    Broadcaster broadcaster,
    DarkWsServer server,
    IHostApplicationLifetime? lifetime = null
) : IHostedService {
    public Task StartAsync(CancellationToken cancellationToken) {
        lifetime?.ApplicationStopping.Register(() => { _ = server.ShutdownAsync(); });
        return backplane.SubscribeAsync(broadcaster.DeliverAsync, cancellationToken).AsTask();
    }

    public Task StopAsync(CancellationToken cancellationToken) {
        return server.ShutdownAsync(cancellationToken);
    }
}
