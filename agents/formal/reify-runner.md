# Reify and Runner Projection

`urex` uses `kont` terms for protocol/effect expression and runner-backed surfaces for concrete observation.

## Reify Boundary

```text
Eff[A] -> Reify -> Expr[A] -> StepExpr
```

`EffHandler` and `SessionHandler` lower a protocol to a source expression. The runner owns the connection state separately.

The factory returns an `Eff`. `kont.Reify` then runs it to the first operation or return. For example, the continuation of `Bind(Pure(x), f)` can close a connection before any operation appears. `step.StartExpr` calls `kont.StepExpr` and pairs the resulting suspension with the connection context.

## Ownership across callbacks

Several paths can reach one runner for the same accept. A buffered path can revisit A after B arrives. A registered runner marks each connection before calling its factory and clears that mark on disconnect. Even a role that finishes immediately starts only once. Middleware still delegates each live visit. [History criterion](../../proofs/Urex/Room.lean) · [Interleaved accepts](../../protocol_reentry_test.go) · [Receipt test](../../effhandler_internal_test.go)

The [connection table](../../runtime_bind.go) records who owns the next operation.

| Entry | Owner |
| --- | --- |
| Absent | No role |
| Present with a nil value | The turn starting a protocol or advancing a session |
| Effect record with only the context and queue available | The turn checking or delivering the reply |
| Present with a wait | The handler, until a matching event takes the wait or cleanup discards it |

On first registration, a runner constructed with this runtime marks the live connections it already serves. A parked operation must belong to the current admission. A pending close for an earlier connection on the same descriptor leaves the replacement unmarked.

A runner constructed without a runtime ends its standalone roles when it binds. The runner discards parked waits and removes running entries. A [decision that registers its own handler](../../protocol_reentry_test.go) therefore loses permission to publish. The first runtime accept starts a fresh role.

The [effect runner](../../effhandler.go) takes the suspension out of the view before checking its guard. A nested callback can read the context or queue input, but `step.Match` finds no available operation. The runner checks that the same record remains after the guard and after resumption. [Reply tests](../../effhandler_internal_test.go)

A nested `HandleDisconnect` for this connection or `HandleStop` removes the running entry. Calling `Runtime.Stop` during dispatch records a shutdown request and leaves the current turn in control.

Callbacks run synchronously. When a callback returns normally, any replacement has already parked or finished. Only the original turn can still have a running entry. This lets a turn detect retirement even in standalone use. A bound runtime also checks the original connection admission. [Identity proof](../../proofs/README.md#ownership-across-nested-callbacks) · [Handoff criterion](../../proofs/Urex/Room.lean) · [Reentry tests](../../protocol_reentry_test.go)

Check ownership before reifying a factory result, publishing a permitted [transition](../../session_observation.go) or exposing a new wait. If a continuation retires its role after publication, the update stands and the runner discards the returned wait. [Startup cases](../../session_internal_test.go)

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
