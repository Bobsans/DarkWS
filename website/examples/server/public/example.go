server.Handle(s, "system:ping", func(ctx context.Context, _ server.NoData) (map[string]time.Time, error) {
    return map[string]time.Time{"serverTime": time.Now().UTC()}, nil
}, server.AllowAnonymous)
