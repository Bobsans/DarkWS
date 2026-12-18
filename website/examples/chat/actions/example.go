type SendInput struct {
    Text string `json:"text"`
}

func registerChat(s *server.Server, history *History) {
    server.Handle(s, "chat:history", func(ctx context.Context, _ server.NoData) ([]ChatMessage, error) {
        return history.latest(), nil
    })
    server.Handle(s, "chat:send", func(ctx context.Context, input SendInput) (server.NoData, error) {
        text := strings.TrimSpace(input.Text)
        if text == "" || len(utf16.Encode([]rune(input.Text))) > 500 {
            return server.NoData{}, server.Error("chat:invalid-text")
        }
        author := server.SessionFromContext(ctx).Value.(string)
        message := ChatMessage{author, text, time.Now().UTC()}
        history.add(message)
        return server.NoData{}, s.Publish(ctx, server.ToGroup("chat"), "chat:message", message)
    })
}
