using System.ComponentModel;
using System.Diagnostics;
using NUnit.Framework;

namespace DarkWS.Interop;

internal static class GoTest {
    internal static async Task RunAsync(string package, string test, Uri endpoint, params (string Key, string Value)[] variables) {
        var root = new DirectoryInfo(AppContext.BaseDirectory);
        while (root is not null && !File.Exists(Path.Combine(root.FullName, "DarkWS.sln"))) {
            root = root.Parent;
        }

        Assert.That(root, Is.Not.Null);
        var start = new ProcessStartInfo("go") {
            WorkingDirectory = Path.Combine(root!.FullName, "go"),
            UseShellExecute = false,
            RedirectStandardOutput = true,
            RedirectStandardError = true,
            ArgumentList = { "test", "-mod=readonly", "-count=1", "-cover", "-v", "-run", $"^{test}$", package }
        };
        start.Environment["DARKWS_TEST_ENDPOINT"] = endpoint.AbsoluteUri;
        foreach (var (key, value) in variables) {
            start.Environment[key] = value;
        }
        using var process = new Process { StartInfo = start };
        try {
            process.Start();
        } catch (Win32Exception error) when (error.NativeErrorCode == 2 &&
            !string.Equals(Environment.GetEnvironmentVariable("CI"), "true", StringComparison.OrdinalIgnoreCase)) {
            Assert.Ignore("Install Go to run Go interoperability tests.");
        }

        using var timeout = new CancellationTokenSource(TimeSpan.FromMinutes(3));
        var stdout = process.StandardOutput.ReadToEndAsync(timeout.Token);
        var stderr = process.StandardError.ReadToEndAsync(timeout.Token);
        try {
            await process.WaitForExitAsync(timeout.Token);
        } catch (OperationCanceledException) {
            process.Kill(entireProcessTree: true);
            throw;
        }

        var log = await stdout + await stderr;
        Assert.That(process.ExitCode, Is.Zero, log);
        Assert.That(log, Does.Contain($"--- PASS: {test} "), log);
        TestContext.Out.WriteLine(log);
    }
}
