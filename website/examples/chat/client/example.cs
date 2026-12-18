using DarkWS.Client;

await using var chat = new DarkWsClient(new DarkWsClientOptions {
    Endpoint = new Uri("ws://127.0.0.1:5000/ws"),
    AuthenticationTokenProvider = _ => ValueTask.FromResult<string?>("Alice")
});
using var subscription = chat.On<ChatMessage>("chat:message",
    message => Console.WriteLine($"{message.Author}: {message.Text}"));
var history = await chat.RequestAsync<ChatMessage[]>("chat:history");
foreach (var message in history) {
    Console.WriteLine($"{message.Author}: {message.Text}");
}
await chat.RequestAsync("chat:send", new { text = "Hello" });
Console.ReadLine();

public sealed record ChatMessage(string Author, string Text, DateTimeOffset SentAt);
