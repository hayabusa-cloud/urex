# Design middleware

Choose the events to intercept and the position of the wrapper in the handler graph. Write the action for each event, including how often it delegates and when the call returns. `HandlerTree` applies wrappers from root to leaf. [Composition order](../compose.md#ordered-middleware)

1. Classify continuation use before claiming correspondence with a shallow handler.

   ```text
   AffineMiddleware =
     {m |
       callsNext(m,event,next) <= 1
       /\ noEscape(next,m,event)
       /\ (callsNext(m,event,next) = 0
           -> zeroCallDischarge(m,event,next))}

   HostOnlyMiddleware = Middleware \ AffineMiddleware
   ```

   A zero-call branch must discharge the source continuation at a terminal point. A multi-call wrapper needs a separate proof that it can duplicate every affected resource, session authority, continuation, and completion token. [Shallow handlers](../refs/shallow-handlers.md)
2. Bound copied per-connection state and specify overflow and finalization. A shared message slice needs `cap == len` so delegation cannot overwrite the undispatched suffix. A `ConnFinalizer` releases the wrapper's state even when disconnect delivery is suppressed. Preserve active callback borrows.
3. Expose an external container's children through `RuntimeChildrenProvider` and each runtime-aware node's owner through `RuntimeBinder`. Keep raw descriptors and completion routing with the runtime. [Handler binding](../guide/code-rules.md#handlertree-and-codedispatcher)
4. Test the paths the wrapper can alter. Check `HandleTicked` aggregation for timer wrappers, `WithConnContext` ordering for guards, and several messages in one callback for framers. Measure copies and allocations on the affected path. [Middleware examples](../../docs/middleware/README.md)

Document the events, delegation order, state owner and bound, and the terminal cleanup that callers can rely on.
