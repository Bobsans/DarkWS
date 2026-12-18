---
title: Connection
---

# Connection

Use one client per endpoint and identity. Share it across concurrent calls. Use a separate client for a different account. See [Getting started](../getting-started.md) for a local server.

Run the installation command from your application project. For Go, use a module next to the DarkWS checkout in `../DarkWS`.

<CodeExample name="install/client" />

## Wait for readiness

<CodeExample name="client/connect" />

Connect explicitly if you need to listen before making a request. With a [token provider](authentication.md), readiness includes authentication.

| SDK | Opening | Closing |
| --- | --- | --- |
| C# | First request or `ConnectAsync` | `CloseAsync` permits reuse. `DisposeAsync` releases the client |
| Go | `Dial` waits for readiness. `New` connects on first use | `Disconnect` permits reuse. `Close` releases the client |
| TypeScript | `connect()` starts opening. `connectAsync()` waits. Calls can queue during connection | `close()` initiates closing. `dispose()` is final |

See the [shared lifecycle contract and API mapping](../protocol.md#client-lifecycle-contract) for all three clients.

## Configure a client

<CodeExample name="client/options" />

See [C# options and DI](dotnet.md), [Go options](go.md) and [TypeScript options and lazy initialization](browser.md). For transport failures, see [Reconnection](reconnection.md).
