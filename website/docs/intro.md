---
slug: /
sidebar_position: 1
title: Introduction
---

# DarkWS

DarkWS carries requests, replies and broadcasts over one WebSocket. Run a server in C# or Go and call it from C#, Go or TypeScript. Mix SDKs freely when both ends use the same action names and JSON shapes.

**[Get started](getting-started.md)** with a complete application, or review the [core concepts](concepts.md). Select a language on any example to change all compatible examples across the site.

## Handle a request

<CodeExample name="server/sum" />

## Call it from a client

<CodeExample name="client/sum" />

## Packages

| Package | Purpose |
| --- | --- |
| `DarkWS` | ASP.NET Core server with an in-memory backplane |
| `DarkWS.Redis` | Redis backplane for multi-instance deployments |
| `DarkWS.Client` | Async .NET client with typed requests and broadcasts |
| `DarkWS.Client.DependencyInjection` | Optional Microsoft DI registration of `IDarkWsClient` |
| `DarkWS.Testing` | Handler unit tests and registered action tests without sockets |
| `darkws` (npm) | Dependency-free ESM browser client with TypeScript declarations |
| `go/v5` | Go server, client and Redis adapter (local checkout before first release) |

These pages cover the current 5.x source. Official packages share a release version. WebSocket and Redis have independent [protocol versions](protocol.md). Upgrade peers in either order within a protocol major.

## Requirements

- The .NET packages target .NET 8, 9, and 10. The three targets are intentional:
  .NET 8 detects dead connections with an application receive timeout, while
  .NET 9 and later use transport PING/PONG timeouts.
- The browser package targets modern browsers with native `WebSocket`. It also
  runs on any runtime with a global `WebSocket`, such as Node.js 22 and later.
- Native AOT and trimmed publishing are not supported: handler discovery, compiled
  delegates, and JSON serialization use reflection and runtime code generation.
- The Go SDK requires Go 1.24 or newer.
