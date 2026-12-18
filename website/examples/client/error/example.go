_, err := c.Call(ctx, "message:delete", map[string]string{"id": id})
var response *client.ResponseError
if errors.As(err, &response) && response.Code == "message:forbidden" {
    showForbidden()
    return nil
}
return err
