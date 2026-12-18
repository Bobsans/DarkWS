func TestSum(t *testing.T) {
    s := server.New(nil)
    defer s.Close()
    registerSum(s) // Register the action above.
    host := httptest.NewServer(s)
    defer host.Close()
    ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
    defer cancel()
    c, err := client.Dial(ctx, "ws"+strings.TrimPrefix(host.URL, "http"), nil)
    if err != nil {
        t.Fatal(err)
    }
    defer c.Close()
    result, err := client.Request[map[string]int](ctx, c, "math:sum", Sum{Left: 2, Right: 3})
    if err != nil || result["value"] != 5 {
        t.Fatalf("unexpected result %v, error %v", result, err)
    }
}
