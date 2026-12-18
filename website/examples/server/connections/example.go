func onlineInAccount(s *server.Server, accountID string) int {
    return len(s.Connections().GetByGroup("account:" + accountID))
}

// Obtain groups from a trusted source for the admitted session.
func updateGroups(ctx context.Context, s *server.Server, groups []string) bool {
    conn, ok := server.ConnectionFromContext(ctx)
    if !ok || conn.Session == nil {
        return false
    }
    conn.Session.Groups = groups
    return s.Connections().Refresh(conn)
}
