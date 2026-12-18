c, err := client.Dial(ctx, endpoint, &client.Options{Token: loadToken})
if err != nil {
    return err
}
defer c.Close()
