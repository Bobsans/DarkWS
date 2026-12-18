# DarkWS WebSocket Protocol 1.0

This specification defines the baseline for clients and servers. See the
[compatibility policy](compatibility.md) for upgrades and the
[transcript](test-vectors/websocket.json) for executable examples.

## Connection

Open a WebSocket on the application endpoint (commonly `/ws`). The application
chooses the path, transport security, allowed origins and credentials. It can
authenticate during the HTTP upgrade, including via the configured query key
(default `token`). Once upgraded, either peer can send immediately. There is no
required greeting, version field, subprotocol or negotiation request.

Send one UTF-8 text message per command or JSON object. Reassemble fragments
before parsing. Binary messages are outside this contract. The default receive
limit is 1 MiB per complete message. An oversized message can close the socket
with 1009. A client rejecting binary messages can close with 1003.

## JSON messages

| Direction | Kind | Example |
| --- | --- | --- |
| Client to server | Request | `{"id":"7","action":"math:sum","data":[2,3]}` |
| Server to client | Success | `{"id":"7","data":5}` |
| Server to client | Error | `{"id":"8","error":"validation","data":{"field":"name"}}` |
| Server to client | Broadcast | `{"id":"@","action":"room:changed","data":null}` |

- Emit the exact lowercase field names above. Member order and whitespace are
  insignificant. Use strings for `id`, `action` and `error`. Action names are
  nonblank and case-sensitive. A colon in an action name is an application convention.
- Choose nonblank request IDs unique among outstanding calls on this connection.
  Never reuse an ID while a late reply can still arrive. The server echoes the ID.
  Responses may complete out of order. A broadcast never completes a request.
- A response with an `error` field indicates failure. Treat its value as an opaque
  error code. A success with no result is just `{"id":"7"}`.
- `data` is optional and accepts any JSON value. Preserve the difference between
  missing data and explicit JSON null in replies and broadcasts. Request binding,
  payload keys and application errors belong to the application.
- Reserve `@` for broadcasts and `@auth` for legacy control traffic. Reject requests
  with either ID before dispatch, replying with an empty ID and the invalid-request
  error. For other malformed requests, reply if a string ID can be recovered.
  A sender cannot rely on a response to unparseable input.
- Clients ignore legacy replies with ID `@auth` and valid responses with no
  matching request, including the empty-ID rejection of a reserved request.
  A string `error` field denotes failure even when the string is empty.

### Default server error codes

| Code | Condition |
| --- | --- |
| `darkws:error:invalid-request` | Invalid envelope or incompatible action argument |
| `darkws:error:invalid-action` | Unknown action |
| `darkws:error:authorization-required` | Missing required session |
| `darkws:error:request-failed` | Unhandled action failure |
| `darkws:error:busy` | Request could not be admitted within the queue limit |

Servers can configure these strings. Queue exhaustion can also close the
connection with 1008, particularly when a session command cannot be admitted.

## Text commands and session ordering

Send these literal strings without JSON quoting or a correlation ID.

| Client | Server |
| --- | --- |
| `ping` | `pong` |
| `auth:<token>` | `auth:success` or `auth:failed` |
| `logout` | `logout:success` on completion, connection failure otherwise |

The token is the entire suffix after `auth:`. An empty or blank token fails.
Successful authentication replaces the session. Failed authentication clears
the session by default, although a server may retain it. Logout clears it.
Admit requests and session commands in receive order. Capture each request's
session at admission so later commands cannot change it.

Allow only one outstanding authentication or logout operation per connection.
Ignore acknowledgements that do not match an outstanding command. If the reply
times out after sending has started, close the connection to discard late
acknowledgements. Canceling a command before sending can leave the socket open.
Handle unrelated broadcasts and responses while waiting. After reconnect, finish
any required authentication before releasing queued requests. A disconnect
does not establish whether an action ran. Retry only when safe for that action.

Heartbeat uses application text independently of WebSocket control frames.
Allow one pending ping and expect a text pong. Heartbeats may overtake requests.

## Running the transcript

Start anonymous with default error codes. For each exchange, send a string as
literal text or an object as JSON, then consume the listed replies in order.
Compare JSON structurally. The fixture accepts token `first`. Its anonymous
`public:get` and authenticated `test:get` return the strings in the transcript.
`test:controlled-error` returns the application error shown. `test:broadcast`
sends the caller a notification named by the input string before returning
success without data. This order belongs to the test handler.
