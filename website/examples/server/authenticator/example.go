func authenticate(ctx context.Context, r *http.Request, token string) (*server.Session, error) {
    if token == "" {
        return nil, nil
    }
    ticket, err := validateToken(ctx, token)
    if err != nil {
        return nil, err
    }
    return newSession(ticket.SessionID, AppClaims{ticket.AccountID, ticket.UserID}), nil
}
