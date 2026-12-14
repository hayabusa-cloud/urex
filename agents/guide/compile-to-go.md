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
| `role endpoint` | `Session`, `SessionMiddleware`, `SessionHandler` |
| `chi guard` | `ConnReqExpr` on an existing connection context. Use `GuardExprMiddleware` after `WithConnContext` on accept, or `HandlerTree.UseGuard` with `NewGuardedCodeDispatcher` and a populated context map. Use a policy delivery check for outbound connections without a map entry. |
| `Obs[RuntimeWorld,error]` | `RuntimeWorld` evidence paired with the returned control outcome |
| `Ctrl[E]` | `nil`, `iox.ErrWouldBlock`, `iox.ErrMore`, terminal `error` |
| `Pi policy` | Explicit outcome merge at the selected surface |

## Runtime Recipe

Choose a handler for connection events, middleware for a wrapper, and a policy for admission or delivery guards. `Runtime.Send` can accept the payload before kernel submission. Give the runtime the retry for an accepted send. [Service recipe](../recipes/service.md) · [Admission outcomes](../core.md#admission-and-outcomes)

## Effect Recipe

On accept, `EffHandler` and `EffMiddleware` lower the protocol with `kont.Reify` and `kont.StepExpr` to reach the next operation; outbound `Connect` connections do not start one. `SendDataOp`, `RecvDataOp`, `CloseConnOp`, and `ThrowProtocol` must target the ambient `ConnContext.Conn`. A receive that leaves a suspended successor needs owned data after `HandleData` returns. [Effect bridge](code-rules.md#effect-bridge)

## Session Recipe

Pass the protocol function to `SessionMiddleware` or `NewSessionHandler`. On accept, the bridge creates an endpoint pair and passes the peer to the function. It keeps the driver endpoint, advances the workflow with `sess.Advance` and carries context across suspensions. The protocol supplies the wire mapping, duality evidence, and post-close discipline.

Keep the peer for each connection. When the handler is waiting to receive, send the value once through that connection’s peer. The next data or written callback lets the handler process it. [Peer exchange](../../example_test.go) · [`TestSessionHandlerHandleWrittenAdvances`](../../session_internal_test.go#L493) · [Session bridge](code-rules.md#session-bridge)

## Backend Recipe

For one-shot I/O, retain the token from `Backend.Submit` and match it to `Completion.Token`. Record the returned token on a retry even if its numeric value repeats. For multishot I/O, retain the token and generation in `RouteID`, inspect `HasValue` and `EventErr` on the final event as well, and use `More` for route liveness. When one-shot and stream work share a ring, service both bounded queues on the same owner. [One-shot request](../recipes/request.md) · [Multishot stream](../recipes/stream.md)
