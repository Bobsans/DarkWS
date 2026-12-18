[Handler("message")]
public sealed class MessageHandler(MessageService messages) : HandlerBase<AppSession> {
    [Action("send")]
    public async Task<IResponse> SendAsync(MessageInput input) {
        var result = await messages.SendAsync(Session.UserId, input);
        await PublishAsync(BroadcastTarget.Group($"account:{Session.AccountId}"), "message:created", result);
        return Ok(result);
    }
}
