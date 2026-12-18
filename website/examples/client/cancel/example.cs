using var deadline = new CancellationTokenSource(TimeSpan.FromSeconds(5));
var item = await client.RequestAsync<Item>("item:read", new { id = 42 }, deadline.Token);
