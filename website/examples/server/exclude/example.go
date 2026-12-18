target := server.ToGroups("account:42", "editors").ExceptConnection(server.ConnectionID(ctx))
if err := s.Publish(ctx, target, "document:changed", map[string]int{"documentId": 7}); err != nil {
    return err
}
group := server.ToGroup("account:42").ExceptSession(server.SessionFromContext(ctx).ID)
return s.Publish(ctx, group, "document:changed")
