[Test]
public async Task SendBroadcastsToTheRoom() {
    await using var host = new DarkWsTestHost(builder => {
        builder.Services.AddSingleton<ChatHistory>();
        builder.AddHandlersFromAssemblyContaining<ChatHandler>();
    });
    var alice = host.CreateConnection(Session("alice"));
    var bob = host.CreateConnection(Session("bob"));

    await host.InvokeAsync(alice, "chat:send",
        JsonSerializer.SerializeToElement(new { text = "hi" }), requestId: "1");

    Assert.That(host.Broadcasts.Single().Action, Is.EqualTo("chat:message"));
    using var received = JsonDocument.Parse(bob.SentMessages.Single());
    Assert.That(received.RootElement.GetProperty("data").GetProperty("text").GetString(), Is.EqualTo("hi"));
}

private static ChatSession Session(string name) => new(
    name, new ClaimsPrincipal(new ClaimsIdentity([new Claim(ClaimTypes.Name, name)], "test")), name);
