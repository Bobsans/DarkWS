readCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
defer cancel()
return client.RequestWithOptions[Item](readCtx, c, "item:read", client.RequestOptions{
    Timeout: 5 * time.Second,
    TimeoutRetries: 1,
    ConnectionClosedRetries: 1,
    RetryJitter: 250 * time.Millisecond,
}, map[string]int{"id": 42})
