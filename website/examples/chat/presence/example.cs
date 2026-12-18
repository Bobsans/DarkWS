public sealed class PresenceHooks(IBroadcaster broadcaster) : DarkWsConnectionHooks {
    public override Task OnOpenAsync(IDarkWsContextAccessor context) =>
        Announce(context, context.Session as ChatSession, "chat:joined");

    public override async Task OnAuthenticatedAsync(IDarkWsContextAccessor context, IDarkWsSession? previousSession) {
        if (previousSession?.Id == context.Session?.Id) return;
        await Announce(context, previousSession as ChatSession, "chat:left");
        await Announce(context, context.Session as ChatSession, "chat:joined");
    }

    public override Task OnCloseAsync(IDarkWsContextAccessor context) =>
        Announce(context, context.Session as ChatSession, "chat:left");

    private Task Announce(IDarkWsContextAccessor context, ChatSession? session, string action) =>
        session is not null
            ? broadcaster.PublishAsync(
                BroadcastTarget.Group("chat").ExceptConnection(context.Connection.Id),
                action, new { session.Name }, context.ConnectionAborted)
            : Task.CompletedTask;
}
