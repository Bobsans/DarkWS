using System.Collections.Concurrent;
using System.Net.WebSockets;
using System.Reflection;
using System.Security.Claims;
using System.Text;
using System.Text.Json;
using System.Text.Json.Nodes;
using System.Text.Json.Serialization;
using DarkWS.Abstractions;
using DarkWS.Test.Project;
using Microsoft.AspNetCore.Authorization;
using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Hosting;
using Microsoft.AspNetCore.Http;
using Microsoft.AspNetCore.TestHost;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Hosting;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Options;
using NUnit.Framework;

namespace DarkWS.Test;

public sealed class AuditRemediationTests {
    [TestCase("@")]
    [TestCase("@auth")]
    public async Task ReservedIdsAreRejectedWithoutBroadcastingOrInvokingAnAction(string id) {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive(JsonSerializer.Serialize(new { id, action = "audit:nullable" }));
        await UntilAsync(() => socket.Sent.Count == 1);
        var response = JsonSerializer.Deserialize<ErrorMessage>(socket.Sent.Single(), Utils.JsonOptions)!;
        Assert.That(response.Id, Is.Empty);
        Assert.That(response.Error, Is.EqualTo("darkws:error:invalid-request"));
        Assert.That(provider.GetRequiredService<Probe>().Calls, Is.Zero);
        socket.EnqueueReceive("{");
        socket.EnqueueReceive("{\"id\":\"valid\",\"action\":\"audit:nullable\"}");
        await UntilAsync(() => socket.Sent.Count == 2);
        Assert.That(provider.GetRequiredService<Probe>().Calls, Is.EqualTo(1));
        Assert.That(provider.GetRequiredService<Probe>().Logs, Is.Empty);
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public void ContextOutsideMessageScopeHasExplicitDiagnosticForEveryProperty() {
        using var provider = CreateProvider();
        using var scope = provider.CreateScope();
        var context = scope.ServiceProvider.GetRequiredService<IDarkWsContextAccessor>();
        foreach (var property in typeof(IDarkWsContextAccessor).GetProperties()) {
            var error = Assert.Throws<TargetInvocationException>(() => property.GetValue(context));
            Assert.That(error!.InnerException, Is.TypeOf<InvalidOperationException>());
            Assert.That(error.InnerException!.Message, Does.Contain("message scope"));
        }
    }

    [Test]
    public void StandardOptionsPipelineIncludesConfigureAndPostConfigure() {
        var services = new ServiceCollection();
        services.Configure<DarkWsOptions>(options => options.MaxMessageSizeBytes = 1024);
        services.AddDarkWs(options => options.MaxMessageSizeBytes = 65536);
        services.Configure<DarkWsOptions>(options => options.MaxMessageSizeBytes = 777);
        services.PostConfigure<DarkWsOptions>(options => options.SendTimeout = TimeSpan.FromSeconds(7));
        using var provider = services.BuildServiceProvider();
        using var scope = provider.CreateScope();
        var options = provider.GetRequiredService<IOptions<DarkWsOptions>>().Value;
        Assert.That(options.MaxMessageSizeBytes, Is.EqualTo(777));
        Assert.That(options.SendTimeout, Is.EqualTo(TimeSpan.FromSeconds(7)));
        Assert.That(provider.GetRequiredService<IOptionsMonitor<DarkWsOptions>>().CurrentValue.MaxMessageSizeBytes, Is.EqualTo(777));
        Assert.That(scope.ServiceProvider.GetRequiredService<IOptionsSnapshot<DarkWsOptions>>().Value.MaxMessageSizeBytes, Is.EqualTo(777));
    }

    [Test]
    public async Task InvalidFinalConfigurationFailsOnHostStartup() {
        using var host = new HostBuilder().ConfigureServices(services => {
            services.AddDarkWs();
            services.PostConfigure<DarkWsOptions>(options => options.ShutdownTimeout = TimeSpan.Zero);
        }).Build();
        await Assert.ThrowsAsync<OptionsValidationException>(async () => await host.StartAsync());
    }

    [TestCase("input", "", true)]
    [TestCase("input", ",\"data\":null", true)]
    [TestCase("input", ",\"data\":{\"text\":[1,2]}", true)]
    [TestCase("number", ",\"data\":99999999999", true)]
    [TestCase("number", "", true)]
    [TestCase("nullable", "", false)]
    [TestCase("nullable", ",\"data\":null", false)]
    [TestCase("nullable-number", "", false)]
    [TestCase("input", ",\"data\":{\"text\":\"ok\"}", false)]
    public async Task PayloadContractDistinguishesInvalidAndNullableInput(string action, string payload, bool invalid) {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection);
        socket.EnqueueReceive($$"""{"id":"payload","action":"audit:{{action}}"{{payload}}}""");
        await UntilAsync(() => socket.Sent.Count == 1);
        using var response = JsonDocument.Parse(socket.Sent.Single());
        Assert.That(response.RootElement.TryGetProperty("error", out var error), Is.EqualTo(invalid));
        if (invalid) {
            Assert.That(error.GetString(), Is.EqualTo("darkws:error:invalid-request"));
        }

        Assert.That(provider.GetRequiredService<Probe>().Calls, Is.EqualTo(invalid ? 0 : 1));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [TestCase(false, false)]
    [TestCase(false, true)]
    [TestCase(true, false)]
    [TestCase(true, true)]
    public async Task NullPayloadOptionOnlyRelaxesReferenceAnnotations(bool allowNullPayloads, bool explicitNull) {
        await using var provider = CreateProvider(options => {
            if (allowNullPayloads) {
                options.AllowNullPayloads = true;
            }
        });
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        var probe = provider.GetRequiredService<Probe>();
        var expectedCalls = 0;
        foreach (var action in new[] { "accept-null", "async-accept-null", "nullable", "nullable-number", "number" }) {
            var data = explicitNull ? ",\"data\":null" : "";
            socket.EnqueueReceive($$"""{"id":"null","action":"audit:{{action}}"{{data}}}""");
            await UntilAsync(() => socket.Sent.Count == 1);
            socket.Sent.TryDequeue(out var bytes);
            using var response = JsonDocument.Parse(bytes!);
            var acceptsNull = action is "nullable" or "nullable-number" ||
                (allowNullPayloads && action is "accept-null" or "async-accept-null");
            if (acceptsNull) {
                expectedCalls++;
                var result = response.RootElement.GetProperty("data");
                if (action is "accept-null" or "async-accept-null") {
                    Assert.That(result.GetBoolean(), Is.True);
                } else {
                    Assert.That(result.ValueKind, Is.EqualTo(JsonValueKind.Null));
                }
            } else {
                Assert.That(response.RootElement.GetProperty("error").GetString(), Is.EqualTo("darkws:error:invalid-request"));
            }
            Assert.That(probe.Calls, Is.EqualTo(expectedCalls));
        }

        // Relaxing null annotations must not disable JSON type checks or numeric range checks.
        foreach (var request in new[] {
            "{\"id\":\"bad\",\"action\":\"audit:input\",\"data\":42}",
            "{\"id\":\"bad\",\"action\":\"audit:number\",\"data\":99999999999}"
        }) {
            socket.EnqueueReceive(request);
            await UntilAsync(() => socket.Sent.Count == 1);
            socket.Sent.TryDequeue(out var bytes);
            Assert.That(JsonSerializer.Deserialize<ErrorMessage>(bytes!, Utils.JsonOptions),
                Is.EqualTo(new ErrorMessage("bad", "darkws:error:invalid-request")));
            Assert.That(probe.Calls, Is.EqualTo(expectedCalls));
        }
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public async Task HandlerJsonExceptionRemainsServerFailureAndSendFailureIsObserved() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("{\"id\":\"server\",\"action\":\"audit:json-error\"}");
        await UntilAsync(() => socket.Sent.Count == 1);
        Assert.That(JsonSerializer.Deserialize<ErrorMessage>(socket.Sent.Single(), Utils.JsonOptions)!.Error, Is.EqualTo("darkws:error:request-failed"));
        socket.SendError = new InvalidOperationException("test write failure");
        socket.EnqueueReceive("{\"id\":\"write\",\"action\":\"audit:nullable\"}");
        await UntilAsync(() => provider.GetRequiredService<Probe>().Logs.Any(log => log.Contains("Cannot process or send response")));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
        Assert.That(socket.WasDisposed, Is.True);
    }

    [TestCase("cycle", "Cannot process or send response for broken")]
    [TestCase("throwing-response", "Cannot process or send response for broken")]
    [TestCase("null", "audit:null failed in")]
    public async Task ResultFailureAnswersWithRequestFailedAndKeepsTheConnection(string action, string log) {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive($$"""{"id":"broken","action":"audit:{{action}}"}""");
        await UntilAsync(() => socket.Sent.Count == 1);
        Assert.That(JsonSerializer.Deserialize<ErrorMessage>(socket.Sent.Single(), Utils.JsonOptions), Is.EqualTo(new ErrorMessage("broken", "darkws:error:request-failed")));
        Assert.That(provider.GetRequiredService<Probe>().Logs, Has.Some.Contains(log));
        socket.EnqueueReceive("{\"id\":\"next\",\"action\":\"audit:nullable\"}");
        await UntilAsync(() => socket.Sent.Count == 2);
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public async Task DeferredResultIsSerializedBeforeTheMessageScopeEnds() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("{\"id\":\"deferred\",\"action\":\"audit:deferred\"}");
        await UntilAsync(() => socket.Sent.Count == 1);
        Assert.That(JsonSerializer.Deserialize<ResponseMessage<int[]>>(socket.Sent.Single(), Utils.JsonOptions)!.Data, Is.EqualTo(new[] { 1, 2 }));
        await UntilAsync(() => provider.GetRequiredService<Probe>().ScopeDisposed);
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public async Task FailureAfterAResponseWasSentIsOnlyLogged() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("{\"id\":\"partial\",\"action\":\"audit:partial\"}");
        await UntilAsync(() => provider.GetRequiredService<Probe>().Logs.Any(log => log.Contains("Cannot process or send response for partial")));
        socket.EnqueueReceive("{\"id\":\"next\",\"action\":\"audit:nullable\"}");
        await UntilAsync(() => socket.Sent.Count == 2);
        Assert.That(socket.Sent.Select(Encoding.UTF8.GetString), Is.EqualTo(new[] { "{\"id\":\"partial\",\"data\":1}", "{\"id\":\"next\",\"data\":null}" }));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public async Task CloseHooksObserveTheShutdownDeadline() {
        var hook = new CloseHook();
        await using var provider = CreateProvider(register: services => services.AddSingleton<DarkWsConnectionHooks>(hook));
        var socket = new TestWebSocket();
        socket.EnqueueClose();
        await provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket)).WaitAsync(TimeSpan.FromSeconds(2));
        // The hook waits for its token, so completing at all proves the deadline fires after entry.
        Assert.That(await hook.CancelledOnEntry.Task.WaitAsync(TimeSpan.FromSeconds(2)), Is.False);
    }

    [Test]
    public async Task RefreshAfterShutdownDoesNotResurrectTheConnection() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        var storage = provider.GetRequiredService<ConnectionStorage>();
        socket.EnqueueClose();
        await provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection).WaitAsync(TimeSpan.FromSeconds(2));
        Assert.That(storage.Add(connection), Is.SameAs(connection));
        Assert.That(storage.GetAll(), Is.Empty);
    }

    [Test]
    public async Task ShutdownIsBoundedAndDefersDisposalUntilUncooperativeHandlerCompletes() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        var probe = provider.GetRequiredService<Probe>();
        socket.EnqueueReceive("{\"id\":\"slow\",\"action\":\"audit:stubborn\"}");
        await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(2));
        socket.EnqueueClose();
        try {
            await accept.WaitAsync(TimeSpan.FromSeconds(2));
            Assert.That(provider.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
            Assert.That(socket.WasAborted, Is.True);
            Assert.That(socket.WasDisposed, Is.False);
            Assert.That(probe.ScopeDisposed, Is.False);
        } finally {
            probe.Release.TrySetResult();
            await UntilAsync(() => socket.WasDisposed);
        }

        Assert.That(probe.ScopeDisposed, Is.True);
        Assert.That(socket.Sent, Is.Empty);
    }

    [TestCase("auth:wait-for-cancellation", false)]
    [TestCase("auth:ignore-cancellation", true)]
    [TestCase("auth:token", false)]
    [TestCase("auth:token", true)]
    [TestCase("logout", false)]
    [TestCase("logout", true)]
    public async Task PeerCloseCancelsAuthenticationAndBoundsUncooperativeCallbacks(string command, bool ignoreCancellation) {
        var inAuthenticator = command is "auth:wait-for-cancellation" or "auth:ignore-cancellation";
        await using var provider = CreateProvider(register: services => {
            if (!inAuthenticator) {
                services.AddSingleton<DarkWsConnectionHooks>(sp => new WaitingAuthenticationHook(sp.GetRequiredService<Probe>(), ignoreCancellation));
            }
        });
        var probe = provider.GetRequiredService<Probe>();
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        using var cancellation = new CancellationTokenSource();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection, cancellation.Token);
        try {
            socket.EnqueueReceive(command);
            await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(2));
            socket.EnqueueClose();
            await accept.WaitAsync(TimeSpan.FromSeconds(2));
            await probe.Cancelled.Task.WaitAsync(TimeSpan.FromSeconds(2));
            Assert.That(cancellation.IsCancellationRequested, Is.False);
            Assert.That(provider.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
            if (ignoreCancellation) {
                Assert.That(socket.WasAborted, Is.True);
                Assert.That(socket.WasDisposed, Is.False);
                if (inAuthenticator) {
                    Assert.That(probe.ScopeDisposed, Is.False);
                }
            } else {
                await UntilAsync(() => socket.WasDisposed);
            }
            connection.CompleteUpgradeRequest();
        } finally {
            probe.Release.TrySetResult();
            cancellation.Cancel();
            await accept.WaitAsync(TimeSpan.FromSeconds(2));
            await UntilAsync(() => socket.WasDisposed);
        }

        if (inAuthenticator) {
            Assert.That(probe.ScopeDisposed, Is.True);
            Assert.That(connection.Session, Is.Null);
        }
        Assert.That(socket.Sent, Is.Empty);
    }

    [TestCase("auth:token")]
    [TestCase("logout")]
    public async Task PeerCloseCancelsCommandWrites(string command) {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket { SendBarrier = new TaskCompletionSource().Task };
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive(command);
        await socket.SendStarted.Task.WaitAsync(TimeSpan.FromSeconds(2));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
        await UntilAsync(() => socket.WasDisposed);
        Assert.That(socket.Sent, Is.Empty);
        Assert.That(provider.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
    }

    [TestCase(false)]
    [TestCase(true)]
    public async Task InitialSessionFailureStillDisposesTheSocket(bool brokenId) {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket();
        var connection = new WebSocketConnection(socket, new DefaultHttpContext { RequestServices = provider }, new BrokenSession(brokenId));
        await provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection).WaitAsync(TimeSpan.FromSeconds(2));
        await UntilAsync(() => socket.WasDisposed);
        Assert.That(connection.IsOpen, Is.False);
        Assert.That(provider.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
    }

    [Test]
    public async Task ShutdownCloseHandshakeHasSameBoundedDeadline() {
        await using var provider = CreateProvider();
        var socket = new TestWebSocket { CloseBarrier = new TaskCompletionSource().Task };
        socket.EnqueueClose();
        await provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket)).WaitAsync(TimeSpan.FromSeconds(2));
        Assert.That(socket.WasAborted, Is.True);
        await UntilAsync(() => socket.WasDisposed);
        Assert.That(socket.WasDisposed, Is.True);
        Assert.That(provider.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
    }

    [Test]
    public async Task SendTimeoutAbortsSocket() {
        var gate = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var socket = new TestWebSocket { SendBarrier = gate.Task };
        using var connection = new WebSocketConnection(socket, new DefaultHttpContext(), null) { SendTimeout = TimeSpan.FromMilliseconds(50) };
        await Assert.ThrowsAsync<TimeoutException>(async () => await connection.SendAsync(new byte[] { 1 }));
        Assert.That(socket.WasAborted, Is.True);
    }

    [Test]
    public async Task QueuedWritesDoNotCountAgainstTheWriteDeadline() {
        await using var provider = CreateProvider(options => options.BroadcastSendTimeout = TimeSpan.FromSeconds(1));
        var socket = new TestWebSocket { SendDelay = TimeSpan.FromMilliseconds(300) };
        using var connection = new WebSocketConnection(socket, new DefaultHttpContext { RequestServices = provider }, null) { SendTimeout = TimeSpan.FromSeconds(1) };
        provider.GetRequiredService<ConnectionStorage>().Add(connection);
        var broadcaster = provider.GetRequiredService<IBroadcaster>();

        // About 3.3 s of writes queue at once on one socket; each write alone fits its 1 s deadline.
        var sends = Enumerable.Range(0, 10)
            .Select(index => broadcaster.PublishAsync(BroadcastTarget.Connection(connection.Id), $"sync-{index}", index))
            .ToList();
        sends.Add(connection.SendAsync("\"reply\""u8.ToArray()));
        await Task.WhenAll(sends).WaitAsync(TimeSpan.FromSeconds(10));

        var messages = socket.Sent.Select(Encoding.UTF8.GetString).ToArray();
        Assert.Multiple(() => {
            Assert.That(socket.WasAborted, Is.False);
            Assert.That(messages, Has.Length.EqualTo(11));
            Assert.That(messages.Take(10).Select(message => JsonNode.Parse(message)!["action"]!.GetValue<string>()), Is.EqualTo(Enumerable.Range(0, 10).Select(index => $"sync-{index}")));
            Assert.That(messages.Last(), Is.EqualTo("\"reply\""));
        });
    }

    [Test]
    public async Task StalledWriteAbortsOnceAndReleasesQueuedWrites() {
        await using var provider = CreateProvider(options => options.BroadcastSendTimeout = TimeSpan.FromMilliseconds(200));
        var socket = new TestWebSocket { SendBarrier = new TaskCompletionSource().Task };
        using var connection = CreateConnection(provider, socket);
        provider.GetRequiredService<ConnectionStorage>().Add(connection);
        var broadcaster = provider.GetRequiredService<IBroadcaster>();

        var sends = Enumerable.Range(0, 5).Select(index => broadcaster.PublishAsync(BroadcastTarget.Connection(connection.Id), $"sync-{index}")).ToArray();
        await Assert.ThrowsAsync<TimeoutException>(async () => await Task.WhenAll(sends).WaitAsync(TimeSpan.FromSeconds(2)));

        Assert.Multiple(() => {
            Assert.That(socket.WasAborted, Is.True);
            Assert.That(socket.Sent, Is.Empty);
            Assert.That(provider.GetRequiredService<Probe>().Logs.Count(log => log.Contains("timed out")), Is.EqualTo(1));
        });
    }

    [Test]
    public async Task OversizeCloseOutputIsBounded() {
        var socket = new TestWebSocket { CloseBarrier = new TaskCompletionSource().Task };
        socket.EnqueueReceive("too large");
        using var connection = new WebSocketConnection(socket, new DefaultHttpContext(), null, 1) { SendTimeout = TimeSpan.FromMilliseconds(50) };
        await Assert.ThrowsAsync<TimeoutException>(async () => await connection.ReceiveMessageAsync());
        Assert.That(socket.WasAborted, Is.True);
    }

    [Test]
    public async Task DisposeDefersResourcesUntilExistingWriterAndWaitersFinish() {
        var gate = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var socket = new TestWebSocket { SendBarrier = gate.Task, IgnoreSendCancellation = true };
        var connection = new WebSocketConnection(socket, new DefaultHttpContext(), null);
        var first = connection.SendAsync(new byte[] { 1 });
        await socket.SendStarted.Task;
        var second = connection.SendAsync(new byte[] { 2 });
        connection.Dispose();
        Assert.That(socket.WasDisposed, Is.False);
        gate.SetResult();
        await Task.WhenAll(first, second).WaitAsync(TimeSpan.FromSeconds(2));
        Assert.That(socket.WasDisposed, Is.True);
        await connection.SendAsync(new byte[] { 3 });
        connection.Dispose();
        Assert.That(socket.Sent, Has.Count.EqualTo(1));
    }

    [Test]
    public async Task BroadcastSerializesOnceAndSharesBytesAcrossRecipients() {
        var converter = new BroadcastConverter();
        await using var provider = CreateProvider(options => options.JsonOptions.Converters.Add(converter));
        var sockets = Enumerable.Range(0, 20).Select(_ => new TestWebSocket()).ToArray();
        var storage = provider.GetRequiredService<ConnectionStorage>();
        foreach (var socket in sockets) {
            storage.Add(CreateConnection(provider, socket));
        }

        await provider.GetRequiredService<Broadcaster>().DeliverAsync(new BroadcastMessage(BroadcastTargetType.All, null, "one", null), default);
        Assert.That(converter.Writes, Is.EqualTo(1));
        var bytes = sockets[0].SentBuffers.Single();
        Assert.That(sockets.All(socket => ReferenceEquals(socket.SentBuffers.Single(), bytes)), Is.True);
        foreach (var connection in storage.GetAll()) {
            connection.Dispose();
        }
    }

    [Test]
    public async Task PublisherCancellationDoesNotCancelDeliveryToOtherConnections() {
        await using var provider = CreateProvider();
        foreach (var service in provider.GetServices<IHostedService>()) {
            await service.StartAsync(default);
        }

        var gate = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var sockets = Enumerable.Range(0, 3).Select(_ => new TestWebSocket { SendBarrier = gate.Task }).ToArray();
        var storage = provider.GetRequiredService<ConnectionStorage>();
        foreach (var socket in sockets) {
            storage.Add(CreateConnection(provider, socket));
        }

        using var publisher = new CancellationTokenSource();
        var broadcast = provider.GetRequiredService<IBroadcaster>().PublishAsync(BroadcastTarget.All, "changed", publisher.Token);
        await Task.WhenAll(sockets.Select(socket => socket.SendStarted.Task)).WaitAsync(TimeSpan.FromSeconds(2));
        publisher.Cancel();
        gate.SetResult();
        await Assert.CatchAsync<OperationCanceledException>(async () => await broadcast.WaitAsync(TimeSpan.FromSeconds(2)));
        Assert.That(sockets.Select(socket => socket.Sent.Count), Is.All.EqualTo(1));
        Assert.That(sockets.Select(socket => socket.WasAborted), Is.All.False);
        foreach (var connection in storage.GetAll()) {
            connection.Dispose();
        }
    }

    [Test]
    public async Task BroadcastStartsRecipientsUpToConfiguredConcurrency() {
        await using var provider = CreateProvider(options => options.MaxConcurrentBroadcastSends = Environment.ProcessorCount + 1);
        var gate = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var sockets = Enumerable.Range(0, Environment.ProcessorCount + 1).Select(_ => new TestWebSocket { SendBarrier = gate.Task }).ToArray();
        var storage = provider.GetRequiredService<ConnectionStorage>();
        foreach (var socket in sockets) {
            storage.Add(CreateConnection(provider, socket));
        }

        var delivery = provider.GetRequiredService<Broadcaster>().DeliverAsync(new BroadcastMessage(BroadcastTargetType.All, null, "changed", null), default).AsTask();
        // More recipients than processors all start at once, so held sockets do not delay the rest.
        await Task.WhenAll(sockets.Select(socket => socket.SendStarted.Task)).WaitAsync(TimeSpan.FromSeconds(2));
        gate.SetResult();
        await delivery.WaitAsync(TimeSpan.FromSeconds(2));
        Assert.That(sockets.Select(socket => socket.Sent.Count), Is.All.EqualTo(1));
        foreach (var connection in storage.GetAll()) {
            connection.Dispose();
        }
    }

    [Test]
    public async Task ActionKeepsItsSessionWhenLogoutArrivesMeanwhile() {
        await using var provider = CreateProvider();
        var probe = provider.GetRequiredService<Probe>();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("auth:first");
        await UntilAsync(() => socket.Sent.Count == 1);
        socket.EnqueueReceive("{\"id\":\"who\",\"action\":\"audit:session-after-release\"}");
        await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(2));
        socket.EnqueueReceive("logout");
        await UntilAsync(() => socket.Sent.Count == 2);
        probe.Release.TrySetResult();
        await UntilAsync(() => socket.Sent.Count == 3);
        Assert.That(JsonSerializer.Deserialize<ResponseMessage<string>>(socket.Sent.Last(), Utils.JsonOptions), Is.EqualTo(new ResponseMessage<string>("who", "first")));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [TestCase(false, false)]
    [TestCase(true, false)]
    [TestCase(true, true)]
    public async Task UpgradeUserFollowsTheAuthenticatorDecision(bool throws, bool acceptAnonymous) {
        var probe = new Probe();
        using var host = await new HostBuilder().ConfigureWebHost(builder => builder
            .UseTestServer()
            .ConfigureServices(services => {
                services.AddRouting();
                services.AddSingleton(probe);
                services.AddLogging(logging => logging.AddProvider(probe));
                services.AddScoped<ScopeLifetime>();
                services.AddScoped<AuditHandler>();
                services.AddDarkWs(options => {
                    if (acceptAnonymous) {
                        options.AcceptAnonymousOnUpgradeAuthenticationException = true;
                    }
                });
                if (throws) {
                    services.AddScoped<IDarkWsAuthenticator, AuditAuthenticator>();
                } else {
                    services.AddScoped<IDarkWsAuthenticator, RejectingAuthenticator>();
                }
            })
            .Configure(app => {
                app.UseRouting();
                // Stands in for cookie authentication whose user the DarkWS authenticator then rejects.
                app.Use((context, next) => {
                    context.User = new ClaimsPrincipal(new ClaimsIdentity([new Claim(ClaimTypes.Name, "cookie")], "Cookie"));
                    return next(context);
                });
                app.UseWebSockets();
                app.UseEndpoints(endpoints => endpoints.MapDarkWs());
            })).StartAsync();
        host.Services.GetRequiredService<DarkWsActionRegistry>().Add(typeof(AuditHandler));
        var client = host.GetTestServer().CreateWebSocketClient();
        var uri = new Uri("ws://localhost/ws?token=throws");
        if (throws && !acceptAnonymous) {
            var error = await Assert.ThrowsAsync<InvalidOperationException>(async () => await client.ConnectAsync(uri, CancellationToken.None));
            Assert.That(error!.Message, Does.Contain("401"));
            Assert.That(host.Services.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
        } else {
            using var socket = await client.ConnectAsync(uri, CancellationToken.None);
            await socket.SendTextAsync("{\"id\":\"user\",\"action\":\"audit:user-authenticated\"}");
            Assert.That(await socket.ReceiveMessage<ResponseMessage<bool>>(), Is.EqualTo(new ResponseMessage<bool>("user", false)));
            Assert.That(host.Services.GetRequiredService<ConnectionStorage>().GetAll().Single().Session, Is.Null);
        }
        Assert.That(probe.Logs.Count(message => message == "DarkWS upgrade authentication failed"), Is.EqualTo(throws ? 1 : 0));
        await host.StopAsync();
    }

    [TestCase(false)]
    [TestCase(true)]
    public async Task UpgradeCancellationIsNotTreatedAsAuthenticationFailure(bool acceptAnonymous) {
        var probe = new Probe();
        using var host = await Setup.CreateBuilder((services, _) => {
            services.AddSingleton(probe);
            services.AddLogging(logging => logging.AddProvider(probe));
            services.AddScoped<IDarkWsAuthenticator, AuditAuthenticator>();
            services.Configure<DarkWsOptions>(options => options.AcceptAnonymousOnUpgradeAuthenticationException = acceptAnonymous);
        }).StartAsync();
        using var cancellation = new CancellationTokenSource();
        var connecting = host.GetTestServer().CreateWebSocketClient()
            .ConnectAsync(new Uri("ws://localhost/ws?token=wait-for-cancellation"), cancellation.Token);
        await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(5));
        cancellation.Cancel();
        await Assert.CatchAsync<OperationCanceledException>(async () => await connecting);
        await probe.Cancelled.Task.WaitAsync(TimeSpan.FromSeconds(5));
        await host.StopAsync();
        Assert.That(probe.Logs, Has.None.EqualTo("DarkWS upgrade authentication failed"));
        Assert.That(host.Services.GetRequiredService<ConnectionStorage>().GetAll(), Is.Empty);
    }

    [Test]
    public async Task TransportlessConnectionTimeoutDoesNotBreakTheBroadcast() {
        await using var provider = CreateProvider(options => options.BroadcastSendTimeout = TimeSpan.FromMilliseconds(50));
        var storage = provider.GetRequiredService<ConnectionStorage>();
        var socket = new TestWebSocket();
        storage.Add(new TransportlessConnection());
        storage.Add(CreateConnection(provider, socket));
        await Assert.ThrowsAsync<TimeoutException>(async () => await provider.GetRequiredService<Broadcaster>().DeliverAsync(new BroadcastMessage(BroadcastTargetType.All, null, "changed", null), default));
        Assert.That(socket.Sent, Has.Count.EqualTo(1));
        Assert.That(provider.GetRequiredService<Probe>().Logs, Has.Some.Contains("Cannot abort"));
        foreach (var connection in storage.GetAll()) {
            connection.Dispose();
        }
    }

    [Test]
    public async Task DefaultAuthenticatorKeepsOneFallbackIdPerConnection() {
        var authenticator = new AspNetDarkWsAuthenticator();
        var user = new ClaimsPrincipal(new ClaimsIdentity([], "Cookie"));
        var context = new DefaultHttpContext { User = user };
        var first = await authenticator.AuthenticateAsync(context, "any", default);
        var second = await authenticator.AuthenticateAsync(context, "other", default);
        Assert.That(second!.Id, Is.EqualTo(first!.Id));
        Assert.That((await authenticator.AuthenticateAsync(new DefaultHttpContext { User = user }, null, default))!.Id, Is.Not.EqualTo(first.Id));
    }

    [Test]
    public async Task DataFieldSurvivesWhenWritingNullForResponsesAndBroadcasts() {
        await using var provider = CreateProvider(options => options.JsonOptions.DefaultIgnoreCondition = JsonIgnoreCondition.WhenWritingNull);
        foreach (var service in provider.GetServices<IHostedService>()) {
            await service.StartAsync(default);
        }

        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("{\"id\":\"empty\",\"action\":\"audit:nullable\"}");
        await UntilAsync(() => socket.Sent.Count == 1);
        await provider.GetRequiredService<IBroadcaster>().PublishAsync<object?>(BroadcastTarget.All, "changed", null);
        await UntilAsync(() => socket.Sent.Count == 2);
        Assert.That(socket.Sent.Select(Encoding.UTF8.GetString), Is.EqualTo(new[] { "{\"id\":\"empty\",\"data\":null}", "{\"id\":\"@\",\"action\":\"changed\",\"data\":null}" }));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [Test]
    public void BroadcastEnvelopeKeepsExplicitNullApartFromMissingData() {
        var options = new JsonSerializerOptions(JsonSerializerDefaults.Web);
        var none = JsonSerializer.Serialize(new BroadcastMessage(BroadcastTargetType.All, null, "a", null), options);
        var explicitNull = JsonSerializer.Serialize(new BroadcastMessage(BroadcastTargetType.All, null, "a", JsonSerializer.SerializeToElement<object?>(null)), options);
        Assert.That(none, Does.Not.Contain("data"));
        Assert.That(JsonSerializer.Deserialize<BroadcastMessage>(none, options)!.Data, Is.Null);
        Assert.That(JsonSerializer.Deserialize<BroadcastMessage>(explicitNull, options)!.Data?.ValueKind, Is.EqualTo(JsonValueKind.Null));
    }

    [TestCase(false)]
    [TestCase(true)]
    public async Task AuthenticationFailureHonorsRetentionAndLogoutAlwaysClearsSession(bool keepSession) {
        var hook = new AuthenticationHook();
        await using var provider = CreateProvider(options => {
            if (keepSession) {
                options.KeepSessionOnFailedAuthentication = true;
            }
        }, services => services.AddSingleton<DarkWsConnectionHooks>(hook));
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        var storage = provider.GetRequiredService<ConnectionStorage>();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection);
        string? expectedSession = null;
        var expectedHooks = 0;
        foreach (var token in new[] { "rejected", "throws", "", "first", "rejected", "second", "", "third", "throws", "last" }) {
            socket.EnqueueReceive("auth:" + token);
            await UntilAsync(() => socket.Sent.Count == 1);
            socket.Sent.TryDequeue(out var bytes);
            var valid = token is "first" or "second" or "third" or "last";
            if (valid || !keepSession) {
                expectedSession = valid ? token : null;
                expectedHooks++;
            }
            Assert.That(Encoding.UTF8.GetString(bytes!), Is.EqualTo(valid ? "auth:success" : "auth:failed"));
            Assert.That(connection.Session?.Id, Is.EqualTo(expectedSession));
            Assert.That(connection.HttpContext.User.Identity?.IsAuthenticated, Is.EqualTo(expectedSession is not null));
            if (connection.Session is not null) {
                Assert.That(connection.HttpContext.User, Is.SameAs(connection.Session.User));
            }
            foreach (var sessionId in new[] { "first", "second", "third", "last" }) {
                Assert.That(storage.GetBySession(sessionId), Has.Count.EqualTo(sessionId == expectedSession ? 1 : 0));
                Assert.That(storage.GetByGroup("session:" + sessionId), Has.Count.EqualTo(sessionId == expectedSession ? 1 : 0));
            }
            Assert.That(hook.Calls, Is.EqualTo(expectedHooks));
        }

        socket.EnqueueReceive("logout");
        await UntilAsync(() => socket.Sent.Count == 1);
        Assert.That(Encoding.UTF8.GetString(socket.Sent.Single()), Is.EqualTo("logout:success"));
        Assert.That(connection.Session, Is.Null);
        Assert.That(connection.HttpContext.User.Identity?.IsAuthenticated, Is.False);
        Assert.That(storage.GetBySession("last"), Is.Empty);
        Assert.That(storage.GetByGroup("session:last"), Is.Empty);
        Assert.That(hook.Calls, Is.EqualTo(expectedHooks + 1));
        Assert.That(connection.IsOpen, Is.True);
        // Every non-empty auth: token resolves the authenticator from its own scope.
        Assert.That(provider.GetRequiredService<Probe>().Authenticators, Is.EqualTo(8));
        Assert.That(provider.GetRequiredService<Probe>().Logs.Count(message => message == "Re-authentication failed"), Is.EqualTo(2));
        socket.EnqueueClose();
        await accept.WaitAsync(TimeSpan.FromSeconds(2));
    }

    [TestCase(true)]
    [TestCase(false)]
    public async Task GracefulStopDrainsReplyBeforeClosing(bool all) {
        await using var provider = CreateProvider(o => o.ShutdownTimeout = TimeSpan.FromSeconds(5));
        var server = provider.GetRequiredService<DarkWsServer>();
        var probe = provider.GetRequiredService<Probe>();
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection);
        socket.EnqueueReceive("""{"id":"one","action":"audit:stubborn"}""");
        await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(3));
        var stopped = all ? server.ShutdownAsync() : server.CloseConnectionAsync(connection.Id);
        Assert.That(stopped.IsCompleted, Is.False);
        Assert.That(server.Stats().ActiveRequests, Is.EqualTo(1));
        socket.EnqueueReceive("""{"id":"two","action":"audit:nullable"}""");
        probe.Release.TrySetResult();
        await Task.WhenAll(stopped, accept).WaitAsync(TimeSpan.FromSeconds(4));
        Assert.That(socket.Sent, Has.Count.EqualTo(1));
        Assert.That(Encoding.UTF8.GetString(socket.Sent.Single()), Does.Contain("one"));
        var stats = server.Stats();
        Assert.That(stats.Completed, Is.EqualTo(1));
        Assert.That(stats.ActiveConnections, Is.Zero);
        Assert.That(stats.ConnectionsClosed, Is.EqualTo(1));
        Assert.That(socket.WasAborted, Is.False);
        await server.ShutdownAsync();
    }

    [Test]
    public async Task GracefulDeadlineForcesUncooperativeAction() {
        await using var provider = CreateProvider();
        var server = provider.GetRequiredService<DarkWsServer>();
        var probe = provider.GetRequiredService<Probe>();
        var socket = new TestWebSocket();
        var accept = provider.GetRequiredService<WebSocketHandler>().AcceptAsync(CreateConnection(provider, socket));
        socket.EnqueueReceive("""{"id":"one","action":"audit:stubborn"}""");
        await probe.Started.Task.WaitAsync(TimeSpan.FromSeconds(3));
        try {
            await Assert.ThrowsAsync<TimeoutException>(async () => await server.ShutdownAsync());
            Assert.That(socket.WasAborted, Is.True);
            Assert.That(server.Stats().ShutdownTimeouts, Is.EqualTo(1));
        } finally {
            probe.Release.TrySetResult();
            await accept.WaitAsync(TimeSpan.FromSeconds(3));
        }
    }

    [Test]
    public async Task FanoutLimitBoundsWritesAndReportsPartialFailure() {
        await using var provider = CreateProvider(o => o.MaxConcurrentBroadcastSends = 2);
        var release = new TaskCompletionSource(TaskCreationOptions.RunContinuationsAsynchronously);
        var sockets = Enumerable.Range(0, 6).Select(_ => new TestWebSocket { SendBarrier = release.Task }).ToArray();
        sockets[0].SendError = new IOException("write failed");
        var storage = provider.GetRequiredService<ConnectionStorage>();
        foreach (var socket in sockets) {
            storage.Add(CreateConnection(provider, socket));
        }
        var delivery = provider.GetRequiredService<Broadcaster>().DeliverAsync(new BroadcastMessage(BroadcastTargetType.All, null, "changed", null), default).AsTask();
        await UntilAsync(() => sockets.Count(socket => socket.SendStarted.Task.IsCompleted) >= 2);
        Assert.That(sockets.Count(socket => socket.SendStarted.Task.IsCompleted), Is.EqualTo(2));
        release.SetResult();
        await Assert.ThrowsAsync<IOException>(async () => await delivery);
        var stats = provider.GetRequiredService<DarkWsServer>().Stats();
        Assert.That(stats.Deliveries, Is.EqualTo(5));
        Assert.That(stats.WriteErrors, Is.EqualTo(1));
        foreach (var connection in storage.GetAll()) {
            connection.Dispose();
        }
    }

    private sealed record GroupSession(string Id, ClaimsPrincipal User, IReadOnlyCollection<string> Groups) : IDarkWsSession;

    [Test]
    public async Task SessionRevisionsRejectStaleGroupUpdatesAndIdentityChanges() {
        await using var provider = CreateProvider();
        var storage = provider.GetRequiredService<ConnectionStorage>();
        var server = provider.GetRequiredService<DarkWsServer>();
        using var connection = CreateConnection(provider, new TestWebSocket());
        storage.Add(connection);
        var session = new GroupSession("user", new ClaimsPrincipal(new ClaimsIdentity([], "test")), ["one"]);
        storage.SetSession(connection, session);
        var snapshot = server.CaptureSession(connection.Id, session)!;
        Assert.That(snapshot.TryRefresh(session with { Id = "other" }), Is.False);
        Assert.That(snapshot.TryRefresh(session with { Groups = [" "] }), Is.False);
        Assert.That(snapshot.TryRefresh(session with { Groups = ["two", "two"] }), Is.True);
        Assert.That(snapshot.TryRefresh(session), Is.False);
        Assert.That(storage.GetByGroup("one"), Is.Empty);
        Assert.That(storage.GetByGroup("two"), Has.Count.EqualTo(1));
        Assert.That(server.CaptureSession(connection.Id, session), Is.Null);
        var next = server.CaptureSession(connection.Id)!;
        storage.SetSession(connection, null);
        Assert.That(next.TryRefresh(session), Is.False);
    }

    [Test]
    public async Task ShutdownWaitsForUpgradeAndRejectsLatePublications() {
        await using var provider = CreateProvider(o => o.ShutdownTimeout = TimeSpan.FromSeconds(5));
        var server = provider.GetRequiredService<DarkWsServer>();
        using var upgrade = server.BeginUpgrade()!;
        var shutdown = server.ShutdownAsync();
        Assert.That(server.Stopping.IsCancellationRequested, Is.True);
        Assert.That(server.BeginUpgrade(), Is.Null);
        Assert.That(shutdown.IsCompleted, Is.False);
        upgrade.Dispose();
        await shutdown.WaitAsync(TimeSpan.FromSeconds(2));
        var broadcaster = provider.GetRequiredService<IBroadcaster>();
        Assert.Throws<InvalidOperationException>(() => { _ = broadcaster.PublishAsync(BroadcastTarget.All, "late"); });
    }

    [Test]
    public async Task HandlerCanRequestOwnGracefulCloseAndReply() {
        await using var provider = CreateProvider(o => o.ShutdownTimeout = TimeSpan.FromSeconds(5));
        var socket = new TestWebSocket();
        var connection = CreateConnection(provider, socket);
        socket.EnqueueReceive("""{"id":"bye","action":"audit:close-self"}""");
        await provider.GetRequiredService<WebSocketHandler>().AcceptAsync(connection).WaitAsync(TimeSpan.FromSeconds(3));
        Assert.That(Encoding.UTF8.GetString(socket.Sent.Single()), Is.EqualTo("""{"id":"bye"}"""));
        Assert.That(socket.WasAborted, Is.False);
    }

    private static ServiceProvider CreateProvider(Action<DarkWsOptions>? configure = null, Action<IServiceCollection>? register = null) {
        var services = new ServiceCollection();
        var probe = new Probe();
        services.AddSingleton(probe);
        services.AddLogging(builder => builder.AddProvider(probe));
        services.AddDarkWs(options => {
            options.ShutdownTimeout = TimeSpan.FromMilliseconds(100);
            configure?.Invoke(options);
        });
        services.AddScoped<AuditHandler>();
        services.AddScoped<ScopeLifetime>();
        services.AddScoped<IDarkWsAuthenticator, AuditAuthenticator>();
        register?.Invoke(services);
        var provider = services.BuildServiceProvider();
        provider.GetRequiredService<DarkWsActionRegistry>().Add(typeof(AuditHandler));
        return provider;
    }

    private static WebSocketConnection CreateConnection(ServiceProvider provider, TestWebSocket socket) => new(socket, new DefaultHttpContext { RequestServices = provider }, null);

    private static async Task UntilAsync(Func<bool> condition) {
        using var timeout = new CancellationTokenSource(TimeSpan.FromSeconds(5));
        while (!condition()) {
            await Task.Delay(10, timeout.Token);
        }
    }

    public sealed class Probe : ILoggerProvider, ILogger {
        public int Calls;
        public int Authenticators;
        public bool ScopeDisposed;
        public TaskCompletionSource Started { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public TaskCompletionSource Release { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public TaskCompletionSource Cancelled { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);
        public ConcurrentQueue<string> Logs { get; } = new();
        public ILogger CreateLogger(string categoryName) => this;
        public void Dispose() { }
        public IDisposable? BeginScope<TState>(TState state) where TState : notnull => null;
        public bool IsEnabled(LogLevel logLevel) => true;
        public void Log<TState>(LogLevel logLevel, EventId eventId, TState state, Exception? exception, Func<TState, Exception?, string> formatter) => Logs.Enqueue(formatter(state, exception));
    }

    public sealed class CloseHook : DarkWsConnectionHooks {
        public TaskCompletionSource<bool> CancelledOnEntry { get; } = new(TaskCreationOptions.RunContinuationsAsynchronously);

        public override async Task OnCloseAsync(IDarkWsContextAccessor context) {
            var cancelled = context.ConnectionAborted.IsCancellationRequested;
            try { await Task.Delay(Timeout.Infinite, context.ConnectionAborted); } catch (OperationCanceledException) { }

            CancelledOnEntry.TrySetResult(cancelled);
        }
    }

    public sealed class AuthenticationHook : DarkWsConnectionHooks {
        public int Calls;
        public override Task OnAuthenticatedAsync(IDarkWsContextAccessor context, IDarkWsSession? previousSession) {
            Calls++;
            return Task.CompletedTask;
        }
    }

    private sealed class WaitingAuthenticationHook(Probe probe, bool ignoreCancellation) : DarkWsConnectionHooks {
        public override async Task OnAuthenticatedAsync(IDarkWsContextAccessor context, IDarkWsSession? previousSession) {
            using var cancellation = context.ConnectionAborted.Register(() => probe.Cancelled.TrySetResult());
            probe.Started.TrySetResult();
            try {
                await (ignoreCancellation ? probe.Release.Task : probe.Release.Task.WaitAsync(context.ConnectionAborted));
            } finally {
                if (context.ConnectionAborted.IsCancellationRequested) {
                    probe.Cancelled.TrySetResult();
                }
            }
        }
    }

    private sealed class BrokenSession(bool brokenId) : IDarkWsSession {
        public string Id => brokenId ? throw new InvalidOperationException("Invalid session id") : "broken";
        public ClaimsPrincipal User { get; } = new();
        public IReadOnlyCollection<string> Groups => throw new InvalidOperationException("Invalid session groups");
    }

    public sealed class ScopeLifetime(Probe probe) : IDisposable {
        public bool Disposed { get; private set; }
        public void Dispose() => Disposed = probe.ScopeDisposed = true;
    }

    [Handler("audit"), AllowAnonymous]
    public sealed class AuditHandler(Probe probe, ScopeLifetime lifetime) : HandlerBase {
        [Action("accept-null")]
        public IResponse AcceptNull(Payload input) {
            probe.Calls++;
            return Ok(input is null);
        }

        [Action("async-accept-null")]
        public Task<IResponse> AcceptNullAsync(Payload input) {
            probe.Calls++;
            return Task.FromResult(Ok(input is null));
        }

        [Action("input")]
        public IResponse Input(Payload input) {
            _ = lifetime;
            probe.Calls++;
            return Ok(input.Text);
        }

        [Action("number")]
        public IResponse Number(int input) {
            probe.Calls++;
            return Ok(input);
        }

        [Action("nullable")]
        public IResponse Nullable(string? input) {
            probe.Calls++;
            return Ok(input);
        }

        [Action("nullable-number")]
        public IResponse NullableNumber(int? input) {
            probe.Calls++;
            return Ok(input);
        }

        [Action("json-error")]
        public IResponse JsonError() => throw new JsonException("handler failure");

        [Action("close-self")]
        public async Task<IResponse> CloseSelf() {
            await Services.GetRequiredService<DarkWsServer>().CloseConnectionAsync(Connection.Id);
            return Ok();
        }

        [Action("stubborn")]
        public async Task<IResponse> Stubborn() {
            probe.Started.TrySetResult();
            await probe.Release.Task;
            return Ok();
        }

        [Action("cycle")]
        public IResponse Cycle() {
            var node = new Node();
            node.Next = node;
            return Ok(node);
        }

        [Action("deferred")]
        public IResponse Deferred() => Ok(Enumerable.Range(1, 2).Select(value => lifetime.Disposed ? throw new ObjectDisposedException(nameof(ScopeLifetime)) : value));

        [Action("null")]
        public IResponse Null() => null!;

        [Action("throwing-response")]
        public IResponse ThrowingResponse() => new FailingResponse(sendFirst: false);

        [Action("partial")]
        public IResponse Partial() => new FailingResponse(sendFirst: true);

        [Action("session-after-release")]
        public async Task<IResponse> SessionAfterRelease() {
            probe.Started.TrySetResult();
            await probe.Release.Task;
            return Ok(Session.Id);
        }

        [Action("user-authenticated")]
        public IResponse UserAuthenticated() => Ok(HttpContext.User.Identity?.IsAuthenticated == true);
    }

    public sealed class RejectingAuthenticator : IDarkWsAuthenticator {
        public ValueTask<IDarkWsSession?> AuthenticateAsync(HttpContext context, string? token, CancellationToken cancellationToken) => ValueTask.FromResult<IDarkWsSession?>(null);
    }

    private sealed class TransportlessConnection : IWebSocketConnection {
        public string Id { get; } = Guid.NewGuid().ToString("N");
        public HttpContext HttpContext { get; } = new DefaultHttpContext();
        public IDarkWsSession? Session => null;
        public bool IsOpen => true;
        public Task SendAsync(ReadOnlyMemory<byte> data, CancellationToken cancellationToken = default) => Task.Delay(Timeout.Infinite, cancellationToken);
        public void Abort() => throw new NotSupportedException("This connection has no transport");
        public Task CloseAsync(CancellationToken cancellationToken = default) => Task.CompletedTask;
        public void Dispose() { }
    }

    public sealed class Node {
        public Node? Next { get; set; }
    }

    private sealed class FailingResponse(bool sendFirst) : IResponse {
        public async Task WriteResultAsync(ResponseContext context, CancellationToken cancellationToken = default) {
            if (sendFirst) {
                await context.SendAsync(new { id = context.RequestId, data = 1 }, cancellationToken);
            }

            throw new InvalidOperationException("response failure");
        }
    }

    public sealed record Payload(string Text);

    public sealed class AuditAuthenticator : IDarkWsAuthenticator, IDisposable {
        private readonly Probe _probe;
        public AuditAuthenticator(Probe probe) {
            _probe = probe;
            Interlocked.Increment(ref probe.Authenticators);
        }

        public async ValueTask<IDarkWsSession?> AuthenticateAsync(HttpContext context, string? token, CancellationToken cancellationToken) {
            if (token == "wait-for-cancellation") {
                _probe.Started.TrySetResult();
                try { await Task.Delay(Timeout.InfiniteTimeSpan, cancellationToken); } finally { _probe.Cancelled.TrySetResult(); }
            }
            if (token == "ignore-cancellation") {
                using var cancellation = cancellationToken.Register(() => _probe.Cancelled.TrySetResult());
                _probe.Started.TrySetResult();
                await _probe.Release.Task;
            }
            if (token is "rejected" or "throws") {
                context.User = new ClaimsPrincipal(new ClaimsIdentity([], "ChangedByAuthenticator"));
            }
            if (token == "throws") {
                throw new InvalidOperationException("test authentication failure");
            }

            return string.IsNullOrEmpty(token) || token == "rejected" ? null : new TestSession(token, new ClaimsPrincipal(new ClaimsIdentity([], "Test")));
        }

        public void Dispose() => _probe.ScopeDisposed = true;
    }

    private sealed class BroadcastConverter : JsonConverter<BroadcastActionMessage> {
        public int Writes;
        public override BroadcastActionMessage Read(ref Utf8JsonReader reader, Type typeToConvert, JsonSerializerOptions options) => throw new NotSupportedException();

        public override void Write(Utf8JsonWriter writer, BroadcastActionMessage value, JsonSerializerOptions options) {
            Writes++;
            writer.WriteStartObject();
            writer.WriteString("id", value.Id);
            writer.WriteString("action", value.Action);
            writer.WriteEndObject();
        }
    }
}
