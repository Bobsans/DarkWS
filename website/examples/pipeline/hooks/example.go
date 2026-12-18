func registerPresence(s *server.Server) {
    s.AddConnectionHooks(server.ConnectionHooks{
        OnOpen: func(ctx context.Context) error {
            log.Printf("opened %s", server.ConnectionID(ctx))
            return nil
        },
        OnAuthenticated: func(ctx context.Context, previous *server.Session) error {
            current := server.SessionFromContext(ctx)
            log.Printf("connection=%s signedIn=%t", server.ConnectionID(ctx), current != nil)
            return nil
        },
        OnClose: func(ctx context.Context) error {
            log.Printf("closed %s", server.ConnectionID(ctx))
            return nil
        },
    })
}
