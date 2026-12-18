await PublishAsync(
    BroadcastTarget.Groups(["account:42", "editors"]).ExceptConnection(Connection.Id),
    "document:changed", new { DocumentId = 7 });

await PublishAsync(
    BroadcastTarget.Group("account:42").ExceptSession(Session.Id),
    "document:changed");
