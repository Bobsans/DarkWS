if _, err := c.Call(ctx, "todo:clear"); err != nil {
    return err
}
