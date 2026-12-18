---
title: Getting started
---

# Getting started

Run one server and any client. Both implementations expose `math:sum` at `/ws`. The input is `{ "left": 2, "right": 3 }` and the response data is `{ "value": 5 }`.

Choose a language above any example. Other examples switch with it wherever that SDK exists. TypeScript runs on the client only.

## 1. Install the server

For C#, start with an empty ASP.NET Core project (`dotnet new web`). For Go 1.24+, create a module (`go mod init example.com/demo`) next to a checkout named `DarkWS`. The Go commands use the local SDK until its first release.

<CodeExample name="install/server" />

## 2. Serve the action

Replace `Program.cs` and run `dotnet run --no-launch-profile`, or save `server/main.go` and run `go run ./server`. The example allows anonymous requests and accepts browser connections from `http://127.0.0.1:5173`. Adjust the [allowed origin](security.md#cross-site-websocket-hijacking) to match your frontend.

<CodeExample name="start/server" />

## 3. Install the client

Use a separate console project (`dotnet new console`), a browser project with a TypeScript bundler, or the same Go module in a second terminal.

<CodeExample name="install/client" />

## 4. Call the action

Run `Program.cs` with `dotnet run`, load the TypeScript entry point in your browser, or run `go run ./client` with the file `client/main.go`. Check the console for `5`.

<CodeExample name="start/client" />

## 5. Notify listeners

Replace the action method or registration. Each call now sends a broadcast as well as a reply.

<CodeExample name="server/summed" />

Subscribe before the request. Keep the client alive while listening. The Go fragment belongs in a function returning `error`.

<CodeExample name="client/summed" />

## 6. Check the result

With `DarkWS.Testing` and NUnit, check the response and broadcast in memory. In Go, move the registration into `func registerSum(s *server.Server)` and use the test HTTP server.

<CodeExample name="start/test" />

## Next steps

- [Authentication and sessions](server/authentication.md) to protect actions.
- [Broadcasts](server/broadcasts.md) for targeted notifications.
- [Build a chat](guides/chat.md) for a complete example.
