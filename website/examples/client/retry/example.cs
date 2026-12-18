var options = new DarkWsClientOptions {
    Endpoint = new Uri("wss://example.com/ws"),
    RequestOptions = action => action == "item:read"
        ? new DarkWsRequestOptions { ConnectionClosedRetries = 1, RetryJitter = TimeSpan.FromMilliseconds(250) }
        : null
};
await using var reader = new DarkWsClient(options);
var item = await reader.RequestWithOptionsAsync<Item>("item:read",
    new DarkWsRequestOptions { Timeout = TimeSpan.FromSeconds(5), TimeoutRetries = 1 },
    new { id = 42 }, ct);
