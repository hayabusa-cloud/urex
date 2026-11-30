# Kernel Projection

The following judgment describes a runtime action and its effect on resource ownership.

## Judgment

```text
J_urex =
  Gamma | Theta |- action @ route : Result | Delta -> Theta'
    ; chi ; (Sigma_0 => Sigma_1) ; Mu ; Phi ; Pi

Obs_urex[P,E] = P x Ctrl[E]
```

## Component Assignment

```text
Gamma = Go type facts, handler interfaces, runtime option values, and state-collection values
Delta = visible request families: accept, connect, recv, send, close, timer,
        cancel, effect_step, session_step
Theta = owned fd, listener, read buffer, accepted send buffer, token route,
        stream route, timer, session endpoint, suspension
chi   = ConnContext, ConnReqExpr, RuntimeWorld, StepIndex, relation witness
Sigma_0 => Sigma_1 = checked role-local session-frontier transition;
        singleton Sigma denotes the current frontier or identity transformer
Mu    = user_data, token route table, completion owner, bounded cross-surface
        queues, cancellation state, queue-first poll order, CQE decode,
        completion slab, and finalization state
Phi   = exactly_once_release, route_freshness, target_terminal_settlement,
        fd_retirement_and_nonreuse_order, affine_resume, local_retry_scope,
        finite_retained_data_bound, direct_effect_receive_payload_ownership,
        MessageBoundary_downstream_capacity_isolation,
        queue_first_nonidle_poll_wait_error_delivery, runtime_binding_reachability,
        and finalization obligations
Obs   = derived progress or acceptance evidence paired with Ctrl[E]
Pi    = explicit outcome-merge policy

Ctrl[E] = {ok, wouldBlock, errMore} + fail(E)
```

## No-Collapse Law

Keep operations (`Delta`), resource authority (`Theta`), context (`chi`) and runner state (`Mu`) distinct. `Sigma` tracks the session frontier. The merge policy `Pi` is independent of that frontier and the temporal obligations in `Phi`. An observed payload/control pair supplies evidence, while a temporal claim still needs its own witness.

Keep `ok`, `wouldBlock` and `errMore` distinct. Read `RuntimeWorld` as an observation. Route CQE evidence through `Mu`. The routing decision `D_route` may consult `Pi`, then `q_out` classifies the evidence in `Ctrl[E]`, and only then may `merge^Pi` combine outcomes.

Deliver a CQE to its owning poller. `CQEResult.BufferMore` describes selected-buffer consumption and `StreamCompletion.More` describes route liveness. Closing an fd and acknowledging a cancellation each leave live targets to settle on their own terminal CQEs.

`urex` may realize operations through `uring`, but the source meaning remains the operation signature plus explicit ownership, context, session, runner, and outcome components.
