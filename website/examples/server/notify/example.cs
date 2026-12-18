public sealed class OrderNotifier(IBroadcaster broadcaster) {
    public Task OrderShippedAsync(Order order, CancellationToken ct) =>
        broadcaster.PublishAsync(
            BroadcastTarget.Group($"account:{order.AccountId}"),
            "order:shipped",
            new { order.Id, order.TrackingNumber },
            ct);
}
