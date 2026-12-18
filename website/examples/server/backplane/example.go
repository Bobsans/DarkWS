func publishUpdate(ctx context.Context, bus server.MessageBackplane) error {
    msg := server.BroadcastMessage{
        Target: server.ToGroups("team", "room").ExceptSession("guest"),
        Action: "room:changed",
        Data:   json.RawMessage(`{"revision":7}`),
    }
    if err := msg.Validate(); err != nil {
        return err
    }
    return bus.Publish(ctx, msg)
}
