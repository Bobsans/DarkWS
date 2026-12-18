func orderShipped(ctx context.Context, s *server.Server, order Order) error {
    group := server.ToGroup("account:" + order.AccountID)
    return s.Publish(ctx, group, "order:shipped", map[string]string{
        "id": order.ID, "trackingNumber": order.TrackingNumber,
    })
}
