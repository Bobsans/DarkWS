var response = await host.RequestAsync(connection, "message:echo", JsonSerializer.SerializeToElement("hello"));
Assert.That(response!.Value.GetProperty("data").GetString(), Is.EqualTo("hello"));
