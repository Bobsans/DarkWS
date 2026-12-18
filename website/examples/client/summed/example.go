updates, err := c.Subscribe("math:summed")
if err != nil {
    return err
}
defer updates.Close()
go func() {
    for data := range updates.C {
        fmt.Println("Someone computed", string(data))
    }
}()
