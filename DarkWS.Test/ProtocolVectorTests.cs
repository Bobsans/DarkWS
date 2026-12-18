using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using Microsoft.AspNetCore.TestHost;
using Microsoft.Extensions.Hosting;
using NUnit.Framework;

namespace DarkWS.Test;

public sealed class ProtocolVectorTests {
    [Test]
    public async Task ServerImplementsWebSocketTranscriptAsync() {
        using var host = await Setup.CreateBuilder().StartAsync();
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(15));
        using var socket = await host.GetTestServer().CreateWebSocketClient()
            .ConnectAsync(new Uri("ws://localhost/ws"), timeout.Token);

        var exchanges = ReadVectors("websocket")["exchanges"]!.AsArray();
        Assert.That(exchanges, Is.Not.Empty);
        foreach (var exchange in exchanges) {
            var request = exchange!["send"]!.ToString();
            await socket.SendTextAsync(request).WaitAsync(timeout.Token);
            foreach (var expected in exchange["receive"]!.AsArray()) {
                var bytes = await socket.ReceiveRawMessage().WaitAsync(timeout.Token);
                var actual = Encoding.UTF8.GetString(bytes);
                if (expected is JsonObject) {
                    Assert.That(JsonNode.DeepEquals(JsonNode.Parse(actual), expected), Is.True,
                        $"Sent {request}, expected {expected}, received {actual}");
                } else {
                    Assert.That(actual, Is.EqualTo(expected!.GetValue<string>()), request);
                }
            }
        }
    }

    [Test]
    public void RedisEnvelopesPreserveTargetsAndPayloads() {
        var vectors = ReadVectors("redis");
        var targets = new List<BroadcastTargetType>();
        foreach (var json in vectors["messages"]!.AsArray()) {
            var message = BroadcastCodec.Decode(Encoding.UTF8.GetBytes(json!.ToJsonString()));
            targets.Add(message.TargetType);
            var encoded = JsonNode.Parse(BroadcastCodec.Encode(message));
            Assert.That(JsonNode.DeepEquals(encoded, json), Is.True, $"Expected {json}, encoded {encoded}");
        }
        Assert.That(targets, Is.EqualTo(new[] {
            BroadcastTargetType.All, BroadcastTargetType.Connection, BroadcastTargetType.Session,
            BroadcastTargetType.Group, BroadcastTargetType.Groups
        }));
        var invalid = vectors["invalid"]!.AsArray();
        Assert.That(invalid, Is.Not.Empty);
        foreach (var json in invalid) {
            Assert.Catch(() => BroadcastCodec.Decode(Encoding.UTF8.GetBytes(json!.ToJsonString())));
        }
    }

    [TestCase("https://app.example", "app.example", true)]
    [TestCase("http://APP.EXAMPLE:8080", "app.example:8080", true)]
    [TestCase("https://app.example", "app.example:8080", false)]
    [TestCase("https://other.example", "app.example", false)]
    [TestCase("https://other.example@app.example", "app.example", false)]
    [TestCase("null", "app.example", false)]
    public void EmptyOriginListRequiresMatchingAuthority(string origin, string host, bool allowed) {
        Assert.That(DarkWsEndpointRouteBuilderExtensions.AllowsOrigin(origin, host, []), Is.EqualTo(allowed));
    }

    [Test]
    public void RedisRejectsDuplicateRoutingKeysButPreservesApplicationData() {
        Assert.Throws<JsonException>(() => BroadcastCodec.Decode("""{"target":4,"target":0,"targetId":null,"action":"bad"}"""u8.ToArray()));
        Assert.Throws<JsonException>(() => BroadcastCodec.Decode("""{"target":4,"targetId":null,"groups":["room"],"action":"a","except":{"sessionId":"a","sessionId":"b"}}"""u8.ToArray()));
        Assert.That(BroadcastCodec.Decode("""{"target":0,"targetId":null,"action":"a","data":{"extra":1}}"""u8.ToArray()).Data!.Value.GetProperty("extra").GetInt32(), Is.EqualTo(1));
    }

    private static JsonNode ReadVectors(string name) {
        var path = Path.Combine(TestContext.CurrentContext.TestDirectory, "test-vectors", $"{name}.json");
        return JsonNode.Parse(File.ReadAllText(path))!;
    }
}
