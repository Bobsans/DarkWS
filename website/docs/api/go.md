---
title: Go packages
---

# Go packages

Use Go 1.24+ with the module `github.com/Bobsans/DarkWS/go/v5`. Run `go doc` inside the `go` directory to inspect the exact checkout.

```bash
go doc -all ./server
go doc -all ./client
go doc -all ./redis
```

| Package | Entry points | Lifetime |
| --- | --- | --- |
| [server](../server/go.md) | `New`, `Handle`, `SessionFromContext`, `Publish` | One `*server.Server` per router endpoint. Call `Close` during shutdown |
| [client](../clients/go.md) | `Dial`, `Request[T]`, `Call`, `Subscribe` | Share a client across calls. Close subscriptions and the client |
| [redis](../server/redis.md#go) | `New`, `UseBackplane`, `Stats` | Attach before serving. Close the server before the Redis client |
