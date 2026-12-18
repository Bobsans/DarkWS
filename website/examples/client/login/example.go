if err := c.Authenticate(ctx, token); err != nil {
    return err
}
if _, err := c.Call(ctx, "message:send", map[string]string{"text": "Hello"}); err != nil {
    return err
}
return c.Logout(ctx)
