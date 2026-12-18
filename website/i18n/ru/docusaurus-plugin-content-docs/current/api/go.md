---
title: Пакеты Go
---

# Пакеты Go

Используйте Go 1.24+ и модуль `github.com/Bobsans/DarkWS/go/v5`. Из каталога `go` выполните `go doc`, чтобы увидеть API текущей версии исходников.

```bash
go doc -all ./server
go doc -all ./client
go doc -all ./redis
```

| Пакет | Точки входа | Время жизни |
| --- | --- | --- |
| [server](../server/go.md) | `New`, `Handle`, `SessionFromContext`, `Publish` | Один `*server.Server` на адрес. При остановке вызовите `Close` |
| [client](../clients/go.md) | `Dial`, `Request[T]`, `Call`, `Subscribe` | Используйте один клиент для нескольких вызовов. Закрывайте подписки и клиент |
| [redis](../server/redis.md#go) | `New`, `UseBackplane`, `Stats` | Подключите до запуска. Закройте сервер до закрытия клиента Redis |
