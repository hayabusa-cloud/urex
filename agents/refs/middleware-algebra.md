# Middleware Algebra

Source: `urex` public `Middleware` API.

```text
Middleware = Handler -> Handler
identity(h) = h
m.Left(n)(h) = m(n(h))
m.Right(n)(h) = n(m(h))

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
```

The endomorphism equations describe ordered host composition. They do not constrain how often a wrapper invokes `next`, whether `next` escapes, or whether a zero-call branch discharges the corresponding source continuation at a legal terminal frontier. Source shallow-handler correspondence therefore requires the separate affine, no-escape, zero-call-discharge predicate; multi-call composition remains host-only unless a duplication proof covers every affected authority.

Follow the handler tree from root to leaf, accumulating middleware in that order. The resulting plan applies the wrappers to the selected handler.

Admission middleware that enforces a capacity bound requires a positive configured capacity. In a runtime-bound handler graph, rejecting new work is a runtime-authority action at the admission frontier; it must not redefine existing connection ownership or turn nonpositive configuration into a normal service policy.
