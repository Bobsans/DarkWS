using System.Security.Claims;
using DarkWS.Abstractions;
using Microsoft.AspNetCore.Builder;
using Microsoft.AspNetCore.Http;
using Microsoft.AspNetCore.Routing;
using Microsoft.Extensions.DependencyInjection;
using Microsoft.Extensions.Logging;
using Microsoft.Extensions.Options;

namespace DarkWS;

/// <summary>Maps DarkWS endpoints in the ASP.NET Core request pipeline.</summary>
public static class DarkWsEndpointRouteBuilderExtensions {
    /// <summary>Maps an authenticated WebSocket endpoint with resource limits and liveness detection. Requires UseWebSockets.</summary>
    public static IEndpointConventionBuilder MapDarkWs(
        this IEndpointRouteBuilder endpoints,
        string pattern = "/ws"
    ) {
        ArgumentNullException.ThrowIfNull(endpoints);
        ArgumentException.ThrowIfNullOrWhiteSpace(pattern);
        return endpoints.Map(pattern, async context => {
            if (!context.WebSockets.IsWebSocketRequest) {
                context.Response.StatusCode = StatusCodes.Status400BadRequest;
                return;
            }

            var options = context.RequestServices.GetRequiredService<IOptions<DarkWsOptions>>().Value;
            // Checked before authentication: a cross-site page must not reach the authenticator with the user's cookies.
            var origin = context.Request.Headers.Origin.ToString();
            if (context.Request.Headers.ContainsKey("Origin") && !AllowsOrigin(origin, context.Request.Host.Value, options.AllowedOrigins)) {
                context.Response.StatusCode = StatusCodes.Status403Forbidden;
                return;
            }

            var server = context.RequestServices.GetRequiredService<DarkWsServer>();
            using var upgrade = server.BeginUpgrade();
            if (upgrade is null) {
                context.Response.StatusCode = StatusCodes.Status503ServiceUnavailable;
                return;
            }
            using var cancellation = CancellationTokenSource.CreateLinkedTokenSource(
                context.RequestAborted,
                server.Stopping
            );

            var token = context.Request.Query[options.AuthenticationQueryParameter].FirstOrDefault();
            var authenticator = context.RequestServices.GetRequiredService<IDarkWsAuthenticator>();
            IDarkWsSession? session = null;
            try {
                session = await authenticator.AuthenticateAsync(context, token, cancellation.Token);
            } catch (OperationCanceledException) when (server.Stopping.IsCancellationRequested && !context.RequestAborted.IsCancellationRequested) {
                context.Response.StatusCode = StatusCodes.Status503ServiceUnavailable;
                return;
            } catch (OperationCanceledException) when (cancellation.IsCancellationRequested) {
                throw;
            } catch (Exception error) {
                Interlocked.Increment(ref server.Counters.AuthenticationErrors);
                // A throwing authenticator is a bug or an outage, unlike a rejected token, which returns null.
                context.RequestServices.GetRequiredService<ILoggerFactory>()
                    .CreateLogger(typeof(DarkWsEndpointRouteBuilderExtensions))
                    .LogError(error, "DarkWS upgrade authentication failed");
                if (!options.AcceptAnonymousOnUpgradeAuthenticationException) {
                    context.Response.StatusCode = StatusCodes.Status401Unauthorized;
                    return;
                }
            }
            if (server.Stopping.IsCancellationRequested) {
                context.Response.StatusCode = StatusCodes.Status503ServiceUnavailable;
                return;
            }
            // HttpContext.User follows the authenticator's decision, as it does after auth:/logout.
            context.User = session?.User ?? new ClaimsPrincipal(new ClaimsIdentity());

            var socket = await context.WebSockets.AcceptWebSocketAsync(new WebSocketAcceptContext {
                KeepAliveInterval = options.KeepAliveInterval,
                DangerousEnableCompression = options.EnableCompression,
                // Compressing every message on its own keeps one message's bytes out of the next one's dictionary.
                DisableServerContextTakeover = true,
#if NET9_0_OR_GREATER
                KeepAliveTimeout = options.KeepAliveTimeout
#endif
            });
            var connection = new WebSocketConnection(socket, context, session, options.MaxMessageSizeBytes) {
                SendTimeout = options.SendTimeout,
                ReceiveIdleTimeout = options.ReceiveIdleTimeout
            };
            try {
                var serving = context.RequestServices.GetRequiredService<WebSocketHandler>()
                    .AcceptAsync(connection, context.RequestAborted);
                upgrade.Dispose();
                await serving;
            } finally {
                // The request ends when this delegate returns; handlers still running past shutdown must not use it.
                connection.CompleteUpgradeRequest();
            }
        });
    }

    internal static bool AllowsOrigin(string origin, string? host, IList<string> allowed) {
        if (!Uri.TryCreate(origin, UriKind.Absolute, out var uri) || uri.Scheme is not ("http" or "https")
            || origin.Length <= uri.Scheme.Length + 3 || !origin.StartsWith(uri.Scheme + "://", StringComparison.OrdinalIgnoreCase)) {
            return false;
        }
        var authority = origin[(uri.Scheme.Length + 3)..];
        if (authority.IndexOfAny(['/', '?', '#', '@', ',', '\\']) >= 0 || authority.Any(char.IsWhiteSpace)) {
            return false;
        }
        return allowed.Count == 0 ? authority.Equals(host, StringComparison.OrdinalIgnoreCase)
            : allowed.Contains(origin, StringComparer.OrdinalIgnoreCase);
    }
}
