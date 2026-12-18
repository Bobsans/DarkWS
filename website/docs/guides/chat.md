---
title: Build a chat
---

# Build a chat

Use the [quickstart packages](../getting-started.md). Both servers support nicknames, the last 50 messages and live updates. The ASP.NET Core version also announces joins and departures.

For Go, concatenate the four Go server fragments into `server/main.go`. For C#, keep the types in separate files, import `DarkWS` and `DarkWS.Abstractions` where needed, and put startup code in `Program.cs`.

## Session and authenticator

Every connection joins the `chat` group. For the demo, the token is simply the
nickname; a real application validates a token here.

<CodeExample name="chat/session" />

## History

Keep the last 50 messages in a thread-safe store shared by all connections.

<CodeExample name="chat/history" />

With several server instances, keep history in a shared store such as a database.

## Handler

<CodeExample name="chat/actions" />

The sender also receives `chat:message`, so every client renders messages the same
way. To render the sender's message locally instead, add
`.ExceptConnection(Connection.Id)` / `.ExceptConnection(server.ConnectionID(ctx))` to the target.

## Presence in ASP.NET Core {#presence}

This optional hook is specific to C#. Skip it on Go.

<CodeExample name="chat/presence" />

Presence handles both upgrade authentication and the browser's post-connect
`authenticationToken` flow. Logout announces the old session's departure;
replacement announces departure before arrival. Anonymous connections emit neither
event, and reusing the same session does not announce a second join.

## Program

<CodeExample name="chat/server" />

## Connect a client {#browser}

Start the server at `http://127.0.0.1:5000`. The console clients send a greeting. The browser client sends what you type and refreshes history on reconnect.

<CodeExample name="chat/client" />

### Browser markup

Serve this markup from `wwwroot/index.html` and load your compiled TypeScript bundle as a module after the form. Open the page in two tabs and send a message.

```html
<ul id="messages"></ul>
<form id="send"><input aria-label="Message" autocomplete="off" required><button>Send</button></form>
```

Reloading history on every `open` covers broadcasts missed while disconnected.
`textContent` keeps user text from being interpreted as HTML.

## Test

Use NUnit with `DarkWS.Testing` in C#, or save `server/chat_test.go` and run `go test ./server` in Go.

<CodeExample name="chat/test" />

## Scaling out

To run several instances, add the [Redis backplane](scaling.md) and move
history to a shared store. The handler, hooks, and browser code do not change.
