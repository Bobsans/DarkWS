type requireRole string

func protectDelete(s *server.Server, hasRole func(any, string) bool) {
    // Register the action with server.Handle before attaching metadata.
    s.SetActionMetadata("message:delete", requireRole("editor"))
    s.AddActionFilter(func(ctx context.Context, action server.ActionContext, next server.Next) (any, error) {
        role, required := action.Action.Metadata.(requireRole)
        if required && (action.Session == nil || !hasRole(action.Session.Value, string(role))) {
            return nil, server.Error("auth:forbidden")
        }
        return next(ctx)
    })
}
