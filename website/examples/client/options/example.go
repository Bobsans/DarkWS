c, err := client.Dial(ctx, "wss://example.com/ws", &client.Options{
    RequestTimeout: 30 * time.Second,
    Token: loadToken,
})
if err != nil {
    return err
}
defer c.Close()
