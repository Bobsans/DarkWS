result, err := client.Request[map[string]int](ctx, c, "math:sum", map[string]int{"left": 2, "right": 3})
if err != nil {
    return err
}
fmt.Println(result["value"]) // 5
