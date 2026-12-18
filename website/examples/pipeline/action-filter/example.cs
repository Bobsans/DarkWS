[AttributeUsage(AttributeTargets.Class | AttributeTargets.Method)]
public sealed class RequireRoleAttribute(string role) : Attribute {
    public string Role { get; } = role;
}

public sealed class RoleFilter : IDarkWsActionFilter {
    public ValueTask<IResponse> InvokeAsync(
        DarkWsActionContext context, Func<ValueTask<IResponse>> next) {
        var required = context.Action.Attributes
            .Concat(context.Action.HandlerAttributes)
            .OfType<RequireRoleAttribute>();
        foreach (var attribute in required) {
            if (context.Session?.User.IsInRole(attribute.Role) != true) {
                return ValueTask.FromResult<IResponse>(new ErrorResponse("auth:forbidden"));
            }
        }
        return next();
    }
}

builder.Services.AddDarkWs().AddActionFilter<RoleFilter>();
