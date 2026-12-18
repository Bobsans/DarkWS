c, err := client.Dial(ctx, "wss://example.com/ws", nil)
if err != nil {
    return err
}
defer c.Close()
