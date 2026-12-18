updates, err := client.Subscribe[Message](c, "message:created")
if err != nil {
    return err
}
defer updates.Close()

select {
case data, ok := <-updates.C:
    if !ok {
        return updates.Err()
    }
    fmt.Println(data.Text)
case <-ctx.Done():
    return ctx.Err()
}
