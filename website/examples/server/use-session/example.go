server.Handle(s, "message:send", func(ctx context.Context, input MessageInput) (Message, error) {
    session := server.SessionFromContext(ctx)
    claims := session.Value.(AppClaims)
    result, err := messages.Send(ctx, claims.UserID, input)
    if err != nil {
        return Message{}, err
    }
    group := server.ToGroup("account:" + claims.AccountID)
    return result, s.Publish(ctx, group, "message:created", result)
})
