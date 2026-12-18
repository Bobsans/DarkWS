using DarkWS.Interop;
using NUnit.Framework;

namespace DarkWS.Client.Test;

public sealed class GoClientTests {
    [Test]
    public async Task GoClientUsesRealDarkWsServerAsync() {
        // The interop transcript sends 24 concurrent requests to exercise correlation.
        await using var server = await TestServer.StartAsync(darkWs: true, concurrency: 24);
        await GoTest.RunAsync("./client", "TestDotNetServer", server.Endpoint);
        Assert.That(server.Connections, Is.GreaterThan(0));
    }
}
