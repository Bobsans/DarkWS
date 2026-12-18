type AppClaims struct {
    AccountID string
    UserID    string
}

func newSession(id string, claims AppClaims) *server.Session {
    return &server.Session{
        ID: id, Value: claims,
        Groups: []string{"account:" + claims.AccountID, "user:" + claims.UserID},
    }
}
