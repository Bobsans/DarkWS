server.Handle(s, "math:sum", func(ctx context.Context, input Sum) (map[string]int, error) {
    result := map[string]int{"value": input.Left + input.Right}
    if err := s.Publish(ctx, server.All(), "math:summed", result); err != nil {
        return nil, err
    }
    return result, nil
}, server.AllowAnonymous)
