using System.Net;
using System.Security.Claims;
using System.Text.Json;
using DarkWS.Abstractions;
using DarkWS.Interop;
using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Hosting;
using Microsoft.AspNetCore.Hosting.Server;
using Microsoft.AspNetCore.Hosting.Server.Features;
using Microsoft.AspNetCore.Http;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Logging;
using NUnit.Framework;

namespace DarkWS.Redis.Test;

public sealed partial class RedisBackplaneTests {
    [Test]
    public async Task GoAndDotNetDeliverBroadcastsThroughRedisAsync() {
        var channel = $"darkws-mixed:{Guid.NewGuid():N}";
        var builder = WebApplication.CreateBuilder();
        builder.Logging.ClearProviders();
        builder.WebHost.ConfigureKestrel(options => options.Listen(IPAddress.Loopback, 0));
        builder.Services.AddSingleton(_connection);
        builder.Services.AddDarkWs()
            .AddHandlersFromAssemblyContaining<ClusterHandler>()
            .AddAuthenticator<ClusterAuthenticator, ClusterSession>()
            .AddRedis(channel);
        await using var app = builder.Build();
        app.UseWebSockets();
        app.MapDarkWs("/ws");
        await app.StartAsync();
        try {
            var addresses = app.Services.GetRequiredService<IServer>().Features.Get<IServerAddressesFeature>()!;
            var endpoint = new UriBuilder(addresses.Addresses.Single()) { Scheme = "ws", Path = "/ws" }.Uri;
            await GoTest.RunAsync("./redis", "TestMixedCluster", endpoint,
                ("DARKWS_TEST_REDIS_HOST", _redis.Hostname),
                ("DARKWS_TEST_REDIS_PORT", _redis.GetMappedPublicPort(6379).ToString()),
                ("DARKWS_TEST_CHANNEL", channel));
        } finally {
            await app.StopAsync();
        }
    }
}

public sealed class ClusterSession(string id) : IDarkWsSession {
    public string Id => id;
    public ClaimsPrincipal User { get; } = new(new ClaimsIdentity([], "test"));
    public IReadOnlyCollection<string> Groups => id == "carol" ? ["outside"] : ["team", "room"];
}

public sealed class ClusterAuthenticator : IDarkWsAuthenticator {
    public ValueTask<IDarkWsSession?> AuthenticateAsync(HttpContext context, string? token, CancellationToken cancellationToken) =>
        ValueTask.FromResult<IDarkWsSession?>(token is "alice" or "bob" or "carol" ? new ClusterSession(token) : null);
}

[Handler("cluster")]
public sealed class ClusterHandler : HandlerBase {
    public sealed record Publication(string Kind, string Action, string Id, JsonElement Data);

    [Action("id")]
    public IResponse GetId() => Ok(Connection.Id);

    [Action("publish")]
    public async Task<IResponse> PublishToClusterAsync(Publication input) {
        var target = input.Kind switch {
            "all" => BroadcastTarget.All,
            "session" => BroadcastTarget.Session(input.Id),
            "connection" => BroadcastTarget.Connection(input.Id),
            "group" => BroadcastTarget.Group(input.Id),
            "union" => BroadcastTarget.Groups(["team", "room", "team"]).ExceptConnection(input.Id).ExceptSession("bob"),
            "exclude" => BroadcastTarget.Group("team").ExceptSession(input.Id),
            _ => throw new ArgumentException("Unknown test target")
        };
        if (input.Data.ValueKind == JsonValueKind.Undefined) {
            await PublishAsync(target, input.Action);
        } else {
            await PublishAsync(target, input.Action, input.Data);
        }
        return Ok();
    }
}
