using DarkWS;
using Microsoft.AspNetCore.Authorization;

var builder = WebApplication.CreateBuilder(args);

builder.Services
    .AddDarkWs(options => options.AllowedOrigins.Add("http://127.0.0.1:5173"))
    .AddHandlersFromAssemblyContaining<Program>();

var app = builder.Build();

app.UseWebSockets();
app.MapDarkWs("/ws");

app.Urls.Add("http://127.0.0.1:5000");
app.Run();

[Handler("math"), AllowAnonymous]
public sealed class MathHandler : HandlerBase {
    [Action("sum")]
    public IResponse Sum(SumInput input) => Ok(new SumResult(input.Left + input.Right));
}

public sealed record SumInput(int Left, int Right);
public sealed record SumResult(int Value);
