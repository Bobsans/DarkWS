public sealed class MetricsFilter(ILogger<MetricsFilter> logger) : IDarkWsRequestFilter {
    public async ValueTask<IResponse> InvokeAsync(
        DarkWsRequestContext context, Func<ValueTask<IResponse>> next) {
        var started = Stopwatch.GetTimestamp();
        try {
            var response = await next();
            var outcome = response is ErrorResponse error ? error.Error : "ok";
            logger.LogInformation("{Action} {Outcome} in {Elapsed}",
                context.ActionName, outcome, Stopwatch.GetElapsedTime(started));
            return response;
        } catch (Exception exception) {
            logger.LogWarning(exception, "{Action} failed", context.ActionName);
            throw;
        }
    }
}

builder.Services.AddDarkWs().AddRequestFilter<MetricsFilter>();
