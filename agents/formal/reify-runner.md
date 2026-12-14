# Reify and Runner Projection

`urex` uses `kont` terms for protocol/effect expression and runner-backed surfaces for concrete observation.

## Reify Boundary

```text
Eff[A] -> Reify -> Expr[A] -> StepExpr
```

`EffHandler` and `SessionHandler` lower a protocol to a source expression. The runner owns the connection state separately.

Several paths can reach one runner during an accept. The runner must decide whether to start before invoking the factory. Otherwise a second invocation can issue another send and replace the continuation waiting for the first receipt. An empty wait slot cannot answer this question for a middleware session that already finished.

Project dispatch onto one registered runner. Poll excludes interleaved inbound accepts. The runner remembers the most recent descriptor and forgets it on a matching disconnect, including when a wrapper suppresses the notification. The [history criterion](../../proofs/Urex/Room.lean) shows why one optional descriptor suffices and when it fails. Middleware still delegates each live visit. [Receipt test](../../effhandler_internal_test.go) · [Session tests](../../session_internal_test.go)

The factory returns an `Eff`. `kont.Reify` then runs it to the first operation or return. For example, the continuation of `Bind(Pure(x), f)` can close a connection before any operation appears. `kont.StepExpr` or `sess.Step` exposes the captured result.

For a runtime-bound runner, the same factory result can follow either a live or a retired connection. The same ambiguity arises for a yielded operation. The [handoff criterion](../../proofs/Urex/Room.lean) requires observing the original admission at each of these returns. If the factory retired it, stop before reification. If evaluation retired it, discard any new suspension before its guard. [Startup cases](../../session_internal_test.go)

## Runner Realization

```text
mu ; ConnContext |-_Mu stepObserve(ConnContext, Expr[A])
  ⇓ frontier ; mu'

frontier =
    done(A)
  | suspend(op, View[ConnContext, Param(op)], resume)
```

## urex Runner Witnesses

`Backend` produces one-shot completions, `StreamBackend` produces multishot completions identified by route, and `Runtime` dispatches connection events by token. The runner owns completion memory (`Mu`). The requested operation belongs to `Delta`, and the view of its context belongs to `chi`.

## Roundtrip Law

```text
reify(reflect(expr)) ->* nf_Expr(expr)
canonical(expr) -> nf_Expr(expr) = expr
reify(reflect(expr)) equiv_sem expr
```

`urex` uses this as the meaning-preservation boundary between ergonomic protocol descriptions and allocation-auditable runtime stepping. Reification is semantic, not structural, identity. It does not by itself prove an allocation bound; source inspection or measurement must support any runtime allocation claim.
