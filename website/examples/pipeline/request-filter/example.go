func registerMetrics(s *server.Server) {
    s.AddRequestFilter(func(ctx context.Context, req server.RequestContext, next server.Next) (any, error) {
        started := time.Now()
        result, err := next(ctx)
        outcome := "ok"
        var public *server.ResponseError
        if errors.As(err, &public) {
            outcome = public.Code
        } else if err != nil {
            outcome = "failed"
        }
        log.Printf("action=%q outcome=%q duration=%s", req.ActionName, outcome, time.Since(started))
        return result, err
    })
}
