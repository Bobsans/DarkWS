[Action("sum")]
public async Task<IResponse> SumAsync(SumInput input) {
    var result = new SumResult(input.Left + input.Right);
    await PublishAsync(BroadcastTarget.All, "math:summed", result);
    return Ok(result);
}
