# Middleware catalog

## Event wrappers

Use an event wrapper to intercept one kind of callback. It receives the downstream `Handler` as `next`. Call the corresponding method once to forward the event, or return to suppress it. A tick wrapper returns `false` to stop the associated timer. [Event constructors](../../middleware.go)

| Event | Constructor |
|---|---|
| Inbound accept, outbound connection, listener ready | `AcceptMiddleware`, `ConnectMiddleware`, `ListenMiddleware` |
| Received data, completed local write | `DataMiddleware`, `WrittenMiddleware` |
| Disconnect, descriptor close | `DisconnectMiddleware`, `CloseMiddleware` |
| Timer tick, error, runtime stop | `TickedMiddleware`, `ErrorMiddleware`, `StopMiddleware` |

## Runtime helpers

| Constructor | Use it when |
|---|---|
| `MaxConnectionsMiddleware` | Accept and connect callbacks share one connection limit. |
| `IdleTimeoutMiddleware` | A registered timer delivers ticks to check inactivity. For deadlines serviced directly by `Poll`, use a [policy](../policy.md). |
| `ConnectionTrackingMiddleware` | You want to create a `Participant` on accept and look it up by connection. |
| `WithConnContext` | Downstream handlers need connection metadata created on accept. |
| `GuardMiddleware` | Data delivery depends on rules over an existing context entry. [Guard order and outbound connections](patterns.md#context-before-guards) |
| `AcceptFilterMiddleware` | An inbound connection must pass a predicate before the next accept handler runs. |

## Protocol helpers

| Constructor | What the next handler or protocol receives |
|---|---|
| `MessageBoundaryMiddleware` | A complete message including its delimiter or header. The boundary function returns the first message’s length, zero for incomplete input, or a negative value for invalid input. A length beyond the buffered bytes is also an error. |
| `FramerMiddleware` / `FramerMiddlewareWithLimit` | In stream mode, a decoded payload without its length prefix. Packet modes preserve each nonempty input event. The [wire limit](safety.md#buffer-lifetime) covers the unfinished frame, unread batch bytes and queued input. An oversized declared frame is rejected before payload allocation. |
| `SessionMiddleware` | A `sess` endpoint workflow started on accept and advanced on its connection’s events. |
| `EffMiddleware` | A connection-scoped effect protocol started on accept that can suspend across callbacks. |

Both decoders reuse per-connection storage after it grows. Completed message slices are mutable and have capacity equal to length. Copy bytes that must outlive the callback. [Decoder examples and sizing](README.md#matching-the-wire-format) · [State cleanup](safety.md#connection-lifetime)

On accept, `SessionMiddleware` parks the [local role](../../agents/guide/compile-to-go.md#session-recipe) at its first permitted operation. To give it a turn before the next data event or write completion, the event loop owner can call `WakeSession(ctx, conn, peer)` with the original peer.
