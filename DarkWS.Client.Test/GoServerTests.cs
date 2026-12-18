using System.ComponentModel;
using System.Diagnostics;
using NUnit.Framework;

namespace DarkWS.Client.Test;

public sealed class GoServerTests {
    [Test]
    public async Task DotNetAndBrowserExchangeMessagesThroughGoAsync() {
        var root = new DirectoryInfo(AppContext.BaseDirectory);
        while (root is not null && !File.Exists(Path.Combine(root.FullName, "DarkWS.sln"))) {
            root = root.Parent;
        }

        Assert.That(root, Is.Not.Null);
        using var process = new Process {
            StartInfo = new ProcessStartInfo("go") {
                WorkingDirectory = Path.Combine(root!.FullName, "go"),
                UseShellExecute = false,
                RedirectStandardInput = true,
                RedirectStandardOutput = true,
                RedirectStandardError = true,
                ArgumentList = { "run", "-mod=readonly", "./internal/interop/cmd" }
            }
        };
        try {
            process.Start();
        } catch (Win32Exception error) when (error.NativeErrorCode == 2 &&
            !string.Equals(Environment.GetEnvironmentVariable("CI"), "true", StringComparison.OrdinalIgnoreCase)) {
            Assert.Ignore("Install Go to run the Go server interoperability test.");
        }

        using var timeout = new CancellationTokenSource(TimeSpan.FromMinutes(3));
        var stderr = process.StandardError.ReadToEndAsync(timeout.Token);
        try {
            var address = await process.StandardOutput.ReadLineAsync(timeout.Token);
            if (address is null) {
                Assert.Fail(await stderr);
            }

            await VerifyClientsAsync(new Uri(address!));
        } finally {
            process.StandardInput.Close();
            try {
                await process.WaitForExitAsync().WaitAsync(TimeSpan.FromSeconds(10));
            } catch (TimeoutException) {
                process.Kill(entireProcessTree: true);
                throw;
            }
        }

        Assert.That(process.ExitCode, Is.Zero, await stderr);
    }

    private static async Task VerifyClientsAsync(Uri endpoint) {
        await using var client = new DarkWsClient(new DarkWsClientOptions {
            Endpoint = endpoint,
            RequestTimeout = TimeSpan.FromSeconds(5),
            PingInterval = TimeSpan.FromMilliseconds(100),
            PongTimeout = TimeSpan.FromSeconds(2)
        });
        var denied = await Assert.ThrowsAsync<DarkWsResponseException>(() => client.RequestAsync("private:value"));
        Assert.That(denied!.Code, Is.EqualTo("darkws:error:authorization-required"));
        await client.AuthenticateAsync("valid");
        Assert.That(await client.RequestAsync<int>("private:value"), Is.EqualTo(123));
        var blocked = await Assert.ThrowsAsync<DarkWsResponseException>(() => client.RequestAsync("private:publish", -7));
        Assert.That(blocked!.Code, Is.EqualTo("test:positive-required"));
        Assert.That(blocked.ErrorData!.Value.GetInt32(), Is.EqualTo(-7));
        await client.RequestAsync("echo:empty");
        Assert.That(await client.RequestAsync<string?>("echo:value", null), Is.Null);
        var rejected = await Assert.ThrowsAsync<DarkWsResponseException>(() => client.RequestAsync("echo:error"));
        Assert.That(rejected!.Code, Is.EqualTo("test:rejected"));
        Assert.That(rejected.ErrorData!.Value.GetInt32(), Is.EqualTo(7));
        var calls = Enumerable.Range(1, 24).Select(n => client.RequestAsync<int>("echo:value", n));
        Assert.That(await Task.WhenAll(calls), Is.EqualTo(Enumerable.Range(1, 24)));

        var changed = new TaskCompletionSource<int>(TaskCreationOptions.RunContinuationsAsynchronously);
        using var subscription = client.On<int>("room:changed", n => changed.TrySetResult(n));
        await BrowserClientTests.RunBrowserAsync("""
            import assert from "node:assert/strict";
            import DarkWs from "./index.js";
            const client = new DarkWs({
              host: process.argv[2], path: "/ws", secure: false, reconnect: false,
              authenticationToken: () => "valid"
            });
            try {
              client.connect();
              assert.equal(await client.request("private:value"), 123);
              const item = { name: "Привет ⚡", n: 17 };
              assert.deepEqual(await client.request("echo:value", item), item);
              assert.equal(await client.request("echo:empty"), undefined);
              assert.equal(await client.request("echo:value", null), null);
              await assert.rejects(client.request("echo:error"), { message: "test:rejected", data: 7 });
              const updates = new Promise(resolve => client.onAction("changed", resolve));
              await client.request("echo:notify");
              assert.deepEqual(await updates, { value: 11 });
              await assert.rejects(client.request("private:publish", -7), { message: "test:positive-required", data: -7 });
              await client.request("private:publish", 42);
              await client.logout();
              await assert.rejects(client.request("private:value"), { message: "darkws:error:authorization-required" });
            } finally {
              client.dispose();
            }
            """, endpoint);
        Assert.That(await changed.Task.WaitAsync(TimeSpan.FromSeconds(5)), Is.EqualTo(42));
        await client.LogoutAsync();
        await Assert.ThrowsAsync<DarkWsResponseException>(() => client.RequestAsync("private:value"));
    }
}
