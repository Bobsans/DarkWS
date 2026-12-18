server.Handle(s, "message:get", func(ctx context.Context, id string) (Message, error) {
    message, found := messages.Find(ctx, id)
    if !found {
        return Message{}, server.Error("message:not-found")
    }
    return message, nil
})
server.Handle(s, "message:count", func(ctx context.Context, _ server.NoData) (int, error) {
    return messages.Count(), nil
})
