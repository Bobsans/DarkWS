using System.Net.WebSockets;
using System.Text.Json;
using System.Text.Json.Nodes;
using NUnit.Framework;

namespace DarkWS.Client.Test;

public sealed class ClientContractTests {
    private static readonly JsonElement Contract = JsonSerializer.Deserialize<JsonElement>(
        File.ReadAllText(Path.Combine(AppContext.BaseDirectory, "clients.json")));

    [Test]
    public async Task DisabledDeadlinesKeepSendingIdlePings() {
        await using var server = await TestServer.StartAsync();
        await using var client = new DarkWsClient(new DarkWsClientOptions {
            Endpoint = server.Endpoint,
            MaxMessageSizeBytes = -1,
            SendTimeout = Timeout.InfiniteTimeSpan,
            ControlTimeout = Timeout.InfiniteTimeSpan,
            PongTimeout = Timeout.InfiniteTimeSpan,
            PingInterval = TimeSpan.FromMilliseconds(50),
            CloseTimeout = TimeSpan.FromMilliseconds(100)
        });
        await client.ConnectAsync();
        var socket = await server.AcceptAsync();
        Assert.That(await TestServer.ReadAsync(socket), Is.EqualTo("ping"));
        Assert.That(await TestServer.ReadAsync(socket), Is.EqualTo("ping"));
        Assert.That(client.State, Is.EqualTo(DarkWsClientState.Connected));
    }

    [Test]
    public async Task SharedClientTranscript() {
        foreach (var session in Contract.GetProperty("sessions").EnumerateArray()) {
            await RunSessionAsync(session);
        }
    }

    private static async Task RunSessionAsync(JsonElement session) {
        await using var server = await TestServer.StartAsync();
        var observed = new TaskCompletionSource<int>(TaskCreationOptions.RunContinuationsAsynchronously);
        var sent = new TaskCompletionSource<string>(TaskCreationOptions.RunContinuationsAsynchronously);
        var logged = new TaskCompletionSource<string>(TaskCreationOptions.RunContinuationsAsynchronously);
        await using var client = new DarkWsClient(new DarkWsClientOptions {
            Endpoint = server.Endpoint,
            AuthenticationTokenProvider = _ => ValueTask.FromResult<string?>("fixture"),
            AllowAnonymous = session.GetProperty("allowAnonymous").GetBoolean(),
            Reconnect = false,
            DisableHeartbeat = true,
            StrictProtocol = false,
            CloseTimeout = TimeSpan.FromMilliseconds(100),
            OnMessage = (_, value) => observed.TrySetResult(value!.Value.GetInt32()),
            OnSend = (action, _) => sent.TrySetResult(action),
            Logger = (name, _) => logged.TrySetResult(name)
        });
        var received = new TaskCompletionSource<int>(TaskCreationOptions.RunContinuationsAsynchronously);
        using var sub = client.On<int>(Contract.GetProperty("action").GetString()!, n => received.TrySetResult(n));
        var queued = client.RequestAsync("queued");
        var socket = await server.AcceptAsync();
        Assert.That(await TestServer.ReadAsync(socket), Is.EqualTo("auth:fixture"));
        await TestServer.SendAsync(socket, Contract.GetProperty("beforeAuth").GetRawText());
        var reply = session.GetProperty("reply").GetString()!;
        await TestServer.SendAsync(socket, reply);
        if (reply == "auth:failed") {
            await Assert.ThrowsAsync<DarkWsResponseException>(async () => await queued);
        } else {
            var request = await TestServer.RequestAsync(socket);
            await TestServer.ReplyAsync(socket, request);
            await queued;
        }

        Assert.That(await sent.Task.WaitAsync(TimeSpan.FromSeconds(5)), Is.EqualTo("auth"));
        Assert.That(await logged.Task.WaitAsync(TimeSpan.FromSeconds(5)), Is.EqualTo("darkws.client.state"));
        Assert.That(client.Stats().Notifications, Is.Zero);
        if (!session.GetProperty("ready").GetBoolean()) {
            Assert.That(client.State, Is.EqualTo(DarkWsClientState.Disconnected));
            return;
        }

        Assert.That(client.State, Is.EqualTo(DarkWsClientState.Connected));
        foreach (var frame in Contract.GetProperty("ignored").EnumerateArray()) {
            await TestServer.SendAsync(socket, frame.GetString()!);
        }
        await TestServer.SendAsync(socket, Contract.GetProperty("afterAuth").GetRawText());
        var expected = Contract.GetProperty("expected").GetInt32();
        Assert.That(await received.Task.WaitAsync(TimeSpan.FromSeconds(5)), Is.EqualTo(expected));
        Assert.That(await observed.Task.WaitAsync(TimeSpan.FromSeconds(5)), Is.EqualTo(expected));
        var ids = new HashSet<string>();
        foreach (var item in Contract.GetProperty("oneWay").EnumerateArray()) {
            var action = item.GetProperty("action").GetString()!;
            if (item.TryGetProperty("data", out var data)) {
                await client.SendActionAsync(action, data);
            } else {
                await client.SendActionAsync(action);
            }

            var message = JsonNode.Parse(await TestServer.ReadAsync(socket))!.AsObject();
            Assert.That(ids.Add(message["id"]!.GetValue<string>()), Is.True);
            message.Remove("id");
            Assert.That(JsonNode.DeepEquals(message, JsonNode.Parse(item.GetRawText())), Is.True);
        }

        var baseline = client.Stats();
        foreach (var item in Contract.GetProperty("requests").EnumerateArray()) {
            var result = client.RequestAsync<JsonElement>(item.GetProperty("action").GetString()!);
            var request = await TestServer.RequestAsync(socket);
            var response = JsonNode.Parse(item.GetProperty("reply").GetRawText())!.AsObject();
            response["id"] = request.GetProperty("id").GetString();
            await TestServer.SendAsync(socket, response.ToJsonString());
            if (response.ContainsKey("error")) {
                var error = await Assert.ThrowsAsync<DarkWsResponseException>(async () => await result);
                Assert.That(error!.Code, Is.EqualTo(response["error"]!.GetValue<string>()));
            } else if (!response.ContainsKey("data")) {
                await Assert.ThrowsAsync<DarkWsProtocolException>(async () => await result);
            } else {
                Assert.That((await result).GetRawText(), Is.EqualTo(response["data"]?.ToJsonString() ?? "null"));
            }
        }

        var stats = client.Stats();
        var counts = Contract.GetProperty("stats");
        Assert.That(stats.Requests - baseline.Requests, Is.EqualTo(counts.GetProperty("requests").GetInt32()));
        Assert.That(stats.RequestErrors - baseline.RequestErrors, Is.EqualTo(counts.GetProperty("requestErrors").GetInt32()));
        Assert.That(stats.Notifications, Is.EqualTo(counts.GetProperty("notifications").GetInt32()));
        Assert.That(stats.PendingRequests, Is.EqualTo(counts.GetProperty("pendingRequests").GetInt32()));
        Assert.That(stats.Subscriptions, Is.EqualTo(counts.GetProperty("subscriptions").GetInt32()));

        var disconnect = Contract.GetProperty("disconnect");
        var disconnected = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        client.StateChanged += (_, change) => {
            if (change.State == DarkWsClientState.Disconnected) {
                disconnected.TrySetResult();
            }
        };
        var drop = client.RequestAsync(disconnect.GetProperty("action").GetString()!);
        var dropRequest = await TestServer.RequestAsync(socket);
        Assert.That(dropRequest.GetProperty("action").GetString(), Is.EqualTo(disconnect.GetProperty("action").GetString()));
        await socket.CloseOutputAsync(WebSocketCloseStatus.EndpointUnavailable, "restart", CancellationToken.None);
        var failure = await Assert.ThrowsAsync<DarkWsConnectionException>(() => drop);
        Assert.That(failure!.Sent, Is.EqualTo(disconnect.GetProperty("sent").GetBoolean()));
        await disconnected.Task.WaitAsync(TimeSpan.FromSeconds(5));
        var stopped = await Assert.ThrowsAsync<DarkWsConnectionException>(() =>
            client.RequestWithOptionsAsync("stopped", new DarkWsRequestOptions { ConnectionClosedRetries = 1 }));
        Assert.That(stopped!.Sent, Is.False);
        Assert.That(server.Connections > 1, Is.EqualTo(disconnect.GetProperty("reopen").GetBoolean()));
    }
}
