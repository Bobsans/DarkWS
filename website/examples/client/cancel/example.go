deadline, cancel := context.WithTimeout(ctx, 5*time.Second)
defer cancel()
item, err := client.Request[Item](deadline, c, "item:read", map[string]int{"id": 42})
if err != nil {
    return err
}
fmt.Println(item)
