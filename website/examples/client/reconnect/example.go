c, err := client.Dial(ctx, endpoint, &client.Options{DisableReconnect: true})
if err != nil {
    return err
}
defer c.Close()
