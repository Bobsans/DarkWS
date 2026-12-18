using DarkWS.Client;

await using var client = new DarkWsClient(new Uri("ws://127.0.0.1:5000/ws"));
var result = await client.RequestAsync<SumResult>("math:sum", new { left = 2, right = 3 });
Console.WriteLine(result.Value); // 5

public sealed record SumResult(int Value);
