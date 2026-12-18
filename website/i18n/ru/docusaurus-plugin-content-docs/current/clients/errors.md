---
title: Обработка ошибок
---

# Обработка ошибок

Обрабатывайте ошибки приложения по публичному коду. Передавайте неожиданные ошибки вызывающему коду и отличайте их от [обрыва связи](reconnection.md).

<CodeExample name="client/error" />

## Особенности SDK

<SdkNotes lang="csharp" />

`DarkWsResponseException` содержит `Code`, `Action`, `RequestId` и необязательное `ErrorData` (`JsonElement?`).

Отмена запроса или таймаут не откатывают работу на сервере. Если запись уже
началась, отмена со стороны вызывающего кода не отменяет общий сокет.

| Исключение | Значение |
| --- | --- |
| `DarkWsResponseException` | Сервер ответил ошибкой |
| `DarkWsTimeoutException` | `Stage` — `Connection`, `Send` или `Response` |
| `DarkWsConnectionException` | Подключение не удалось или закрыто; `CloseStatus`, `CloseReason` |
| `DarkWsProtocolException` | Сервер нарушил протокол; `CloseStatus` |
| `DarkWsClientLimitException` | Достигнут `MaxPendingRequests`; ничего не отправлено |
| `JsonException` | Не удалось преобразовать payload или результат |

Сообщения о сбоях транспорта называют цепочку причин по типу исключения и коду ошибки (например,
`SocketError.ConnectionRefused`), но никогда не по тексту, который может содержать
токен из query-строки endpoint.

<SdkNotes lang="go" />

`*client.TimeoutError` указывает этап в `Stage`. `*client.ConnectionError` содержит `HTTPStatus`, `CloseStatus` и `CloseReason`. `ResponseError` также содержит имя действия и идентификатор запроса.

Используйте `errors.As` для `*client.ResponseError` с полями `Code` и `Data` в виде JSON. Через `errors.Is` проверяйте `client.ErrBusy` (лимит запросов), `client.ErrDisconnected` (обрыв связи), `client.ErrProtocol` (ошибка протокола) и `context.DeadlineExceeded` (истёк срок). `client.ErrNoData` означает отсутствие типизированного результата.

<SdkNotes lang="typescript" />

- Promise разрешается полем `data` из ответа.
- Ответ с ошибкой отклоняет promise с `ErrorResponse`: `message` — код ошибки, `data` —
  необязательные подробности, `request` — отправленный запрос.
- Потеря соединения отклоняет его с `ConnectionClosedError`, отсутствие ответа — с
  `RequestTimeoutError`.

Строковое поле `error`, включая пустую строку, означает ошибку сервера.
По умолчанию некорректный JSON, неверный конверт или нестроковое поле `error`
закрывают соединение и вызывают `clientError`. При `strictProtocol: false`
клиент игнорирует некорректные текстовые сообщения, а при нестроковом `error`
отклоняет только соответствующий запрос. Структуру прикладных данных `data`
клиент не проверяет.

См. [коды ошибок протокола](../protocol.md#error-codes).

<SdkNotes end />
