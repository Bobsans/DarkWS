await using var client = new DarkWsClient(new Uri("wss://example.com/ws"));
await client.ConnectAsync(ct);
