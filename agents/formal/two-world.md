# Two-World Projection

`urex` keeps specification and execution views distinct.

## Worlds

`Eff[A]` expresses a protocol using higher-order functions and handler composition. `Expr[A]` represents the computation with explicit frames that the runtime can step and inspect for allocation costs.

## Bridge

```text
Cont_world --Reify--> Expr_world
Expr_world --Reflect--> Cont_world
reify(reflect(expr)) ->* nf_Expr(expr)
canonical(expr) -> nf_Expr(expr) = expr
reify(reflect(expr)) equiv_sem expr
```

## urex Use

Callers may write a protocol using `Eff`. The runtime steps the reified `Expr` on the hot path. `Backend` and `StreamBackend` supply concrete runner operations. Their scheduling policies must preserve the meaning of the source computation.

The world split makes runtime cost inspectable. It does not, without source or measurement evidence, establish a zero-allocation theorem.
