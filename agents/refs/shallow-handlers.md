# Shallow Handlers

Sources:

- Hillerstrom and Lindley, ["Shallow Effect Handlers"](https://www.research.ed.ac.uk/en/publications/shallow-effect-handlers/).
- `urex` public middleware API.

A shallow handler handles one visible operation. Resuming its continuation leaves the remaining computation outside that clause unless the handler is installed again.

## Correspondence with Go middleware

```text
Middleware = Handler -> Handler

AffineMiddleware =
  {m |
    callsNext(m,event,next) <= 1
    /\ noEscape(next,m,event)
    /\ (callsNext(m,event,next) = 0
        -> zeroCallDischarge(m,event,next))}

zeroCallDischarge(m,event,next) =
  named_terminal_branch(m,event)
  /\ discard(sourceContinuation(next))
  /\ resourceCap(sourceContinuation(next)) = identity(empty_Theta)
  /\ sessionCap(sourceContinuation(next)) = identity(Sigma)

HostOnlyMiddleware = Middleware \ AffineMiddleware
MultiCallMiddleware subset HostOnlyMiddleware

source_shallow_correspondence(m) iff
  m in AffineMiddleware
```

Deep handling rewraps the continuation tail; shallow handling handles one frontier without automatically reinstalling the same clause around the resumed tail. An affine `urex` event wrapper may model that shape when it delegates once without escape, or when a zero-call branch is terminal and discards the corresponding source continuation at an empty resource and identity session frontier. The exported function type enforces none of those properties and also permits multiple calls, so unrestricted `Middleware` is host composition rather than an automatic source shallow handler. A multi-call wrapper needs a separate proof that authority and continuation use are safe.
