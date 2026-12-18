type accountKey struct{}

func registerAccount(s *server.Server) {
    s.AddScopeInitializer(func(ctx context.Context) (context.Context, error) {
        session := server.SessionFromContext(ctx)
        if session == nil {
            return ctx, nil
        }
        return context.WithValue(ctx, accountKey{}, session.ID), nil
    })
}
