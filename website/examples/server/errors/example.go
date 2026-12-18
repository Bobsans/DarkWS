if !canEdit(ctx, id) {
    return server.NoData{}, server.Error("message:forbidden")
}
return server.NoData{}, server.Error("message:invalid", details)
