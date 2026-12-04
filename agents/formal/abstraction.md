# Abstraction Projection

Abstraction maps operations in the Go API back to terms in the formal model.

## Review Direction

Map the Go operation to a judgment, then check the [typing rules](typing.md), [reductions](reduction.md) and [properties](formal-properties.md). Compare the result with the current implementation and say which parts have corresponding source evidence. Resolve a discrepancy in the model before deriving any necessary Go change.

## Common Lifts

```text
Backend.Submit       -> perform submit(one_shot)
Backend.Poll         -> observe completion(one_shot)
StreamBackend.Poll   -> observe completion(route_indexed)
Runtime.Poll         -> dispatch token_routed_event
Handler.HandleData   -> host event clause over Data event
Middleware           -> unrestricted End(Handler)
AffineMiddleware     -> source shallow handler when callsNext <= 1, noEscape(next), and every zero-call branch supplies zeroCallDischarge
HostOnlyMiddleware   -> target wrapper without automatic source-handler correspondence
ConnReqExpr          -> chi requirement over ConnContext
RuntimeWorld         -> chi observation world over runtime snapshot
iofd.FD              -> R[Fd]
*uring.Uring         -> R[Ring]
uring.CQEView        -> Shadow[Ring]
```

## Closure

The mapping must preserve outcome cases, resource scope, route identity, handler order and the conditions for affine middleware. Check the source for queued completions and wait errors on both polling surfaces, progress from `Runtime.Poll`, middleware GoDoc, direct effect receive ownership and the capacity of slices passed to message handlers. The application protocol owns payload encoding.

A mapping needs a source check for the operation it describes. For example, the queue-first rule applies to both polling surfaces. [Poll control](../notes/verification-boundary.md#poll-control)
