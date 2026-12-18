func newServer(logger *slog.Logger) *server.Server {
    return server.New(&server.Options{Logger: logger})
}

func report(logger *slog.Logger, s *server.Server) {
    stats := s.Stats()
    logger.Info("websocket server",
        "connections", stats.ActiveConnections,
        "requests", stats.Requests,
        "failed", stats.Failed,
        "busy", stats.Busy,
        "deliveries", stats.Deliveries,
    )
}
