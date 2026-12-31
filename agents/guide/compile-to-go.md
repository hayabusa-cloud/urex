# Compile to Go

Choose the Go operation that supplies the authority required by the term. For the rest of the judgment, use the [model components](../formal/INDEX.md#projection-map) and [target mappings](../formal/target-mapping.md).

## Mapping

| Model construct | Go surface |
|-----------------|------------|
| `perform send(conn, data)` | `PerformSend`, `SendThen`, `Runtime.Send` |
| `perform recv(conn)` | `PerformRecv`, `RecvBind`, runtime data event |
| `perform close(conn)` | `PerformClose`, `CloseThen`, `Runtime.Close` |
| `perform throwProtocol(conn, err)` | `ThrowProtocol` (`kont.Throw[ProtocolError]`) aborts the continuation. Only the original ambient admission is eligible for close after the error callback. |
| `perform dial(network, address)` | `PerformDial`, `DialBind`, `DialWith`; rejected by connection-scoped `EffHandler` / `EffMiddleware` |
| `perform accept(listener)` | `PerformAccept`, `AcceptBind`, `AcceptWith`; rejected by connection-scoped `EffHandler` / `EffMiddleware` |
| `handleShallow Event` | Per-event middleware proven affine, no-escape, and terminally discharging on every zero-call branch |
| `End(Handler)` | Unrestricted host `Middleware`, `MiddlewareIdentity`, `Left`, `Right`, `Apply` |
| Host-only wrapper | A `Middleware` outside the affine, no-escape, zero-call-discharge subset; no automatic source-handler correspondence |
| `role endpoint` | `*sess.Endpoint` supplied by `SessionMiddleware` or `SessionHandler` |
| `chi guard` | `ConnReqExpr` on an existing connection context. Use `RequireConnExpr` with `GuardMiddleware` after `WithConnContext` on accept, or `HandlerTree.UseGuard` with `NewGuardedCodeDispatcher` and a populated context map. Use a policy delivery check for outbound connections without a map entry. |
| `Obs[RuntimeWorld,error]` | `RuntimeWorld` evidence paired with the returned control outcome |
| `Ctrl[E]` | `nil`, `iox.ErrWouldBlock`, `iox.ErrMore`, terminal `error` |
| `Pi policy` | Explicit outcome merge at the selected surface |

## Runtime Recipe

Choose a handler for connection events, middleware for a wrapper, and a policy for admission or delivery guards. `Runtime.Send` can accept the payload before kernel submission. Give the runtime the retry for an accepted send. [Service recipe](../recipes/service.md) · [Admission outcomes](../core.md#admission-and-outcomes)

## Effect Recipe

On accept, `EffHandler` and `EffMiddleware` lower the protocol with `kont.Reify` and `step.StartExpr` to reach the next operation. Outbound `Connect` connections do not start one. `SendDataOp`, `RecvDataOp`, `CloseConnOp`, and `ThrowProtocol` must target the ambient `ConnContext.Conn`. A receive that leaves a suspended successor needs owned data after `HandleData` returns. [Effect bridge](code-rules.md#effect-bridge)

## Session Recipe

On accept, both [session APIs](../../session.go) create an endpoint pair and pass the peer to the protocol factory. `NewSessionHandler` builds a handler that runs the role immediately until it finishes or blocks. `SessionMiddleware` checks the guard and parks the first pending operation until a wake, data event or write completion. The protocol supplies the wire mapping, duality evidence and post-close discipline.

Keep the peer for each connection. When the handler is waiting to receive, [send the value once](../../example_test.go) through that peer. The next data or written callback lets the handler process it. To wait for owner state between messages, use [`AwaitObservation`](../../examples/session-workflow/main.go) or [`AwaitObservationExpr`](../../examples/roomview/compare.go). To [spend credit once](../../example_test.go), use `AwaitTransition` or `AwaitTransitionExpr`. Decide on the balance after the proposed debit. A hold leaves the balance unchanged. Keep the event stable and the decision free of writes or reentry into another writer of the same state. [Session bridge](code-rules.md#session-bridge)

To retry between callbacks, call `WakeSession(ctx, conn, peer)` on the owner goroutine. For middleware, retain the installed handler as a `urex.SessionWaker` before wrapping it. A true result means the session had a turn. It can still be waiting. A wake bypasses outer middleware, so install required checks with `WithSessionGuard` or `WithSessionMwGuard`.

## Backend Recipe

For one-shot I/O, retain the token from `Backend.Submit` and match it to `Completion.Token`. Record the returned token on a retry even if its numeric value repeats. For multishot I/O, retain the token and generation in `RouteID`, inspect `HasValue` and `EventErr` on the final event as well, and use `More` for route liveness. When one-shot and stream work share a ring, service both bounded queues on the same owner. [One-shot request](../recipes/request.md) · [Multishot stream](../recipes/stream.md)
