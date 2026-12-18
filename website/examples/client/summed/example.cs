using var subscription = client.On<SumResult>("math:summed",
    result => Console.WriteLine($"Someone computed {result.Value}"));
