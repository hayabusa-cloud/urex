# Reify and Runner Projection

`urex` uses `kont` terms for protocol/effect expression and runner-backed surfaces for concrete observation.

## Reify Boundary

```text
Eff[A] -> Reify -> Expr[A] -> StepExpr
```

`EffHandler` and `SessionHandler` lower user-facing workflows before runtime stepping. The lowered expression is still a source computation; it is not runner memory.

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
