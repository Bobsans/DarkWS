type Sum struct {
    Left  int `json:"left"`
    Right int `json:"right"`
}

server.Handle(s, "math:sum", func(ctx context.Context, input Sum) (map[string]int, error) {
    return map[string]int{"value": input.Left + input.Right}, nil
}, server.AllowAnonymous)
