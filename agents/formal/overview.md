# Formal System

The `urex` model tracks types, ownership, context, and protocol state as separate components of a runtime action.

## Judgment

```text
Gamma | Theta |- e @ urex : tau | Delta -> Theta'
  ; chi ; (Sigma_0 => Sigma_1) ; Mu ; Phi ; Pi
```

The judgment uses the ASCII aliases `Gamma = Γ`, `Delta = Δ`, `Theta = Θ`, `chi = χ`, `Sigma = Σ`, `Mu = Μ`, `Phi = Φ`, and `Pi = Π`. The observable carrier `Obs[P,E] = P x Ctrl[E]` is derived outside the source judgment. `Ctrl[E]` records observable control and `Pi` records policy. The arrow `->` denotes the source transition `▷`. The arrow `=>` denotes a session-frontier transformer or logical implication.

| Component | `urex` carrier |
|-----------|----------------|
| `Gamma` | Go values, handlers, middleware, options, operation values, and state-collection values. |
| `Delta` | Effect operations, handler coverage, submit, poll, dispatch. |
| `Theta` | fd, buffer, token, route, timer, endpoint, suspension authorities. |
| `chi` | Context and modal observations: `ConnReqExpr`, guards, `RuntimeWorld`. |
| `Sigma_0 => Sigma_1` | Checked role-local session-frontier transition; `Sigma` alone denotes the current frontier. |
| `Mu` | Runner memory: CQE, `user_data`, token route table, cancellation, queue-first poll order, and step state. |
| `Phi` | Temporal obligations: retry, non-idle poll wait error delivery, target-terminal drain, fd-retirement order, exact-once release, progress checks. |
| `Obs[P,E]` | Derived product of progress or acceptance evidence `P` and control evidence `Ctrl[E]`. |
| `Pi` | Explicit outcome-merge policy over observed controls. |

```text
Ctrl[E] = ok | wouldBlock | errMore | fail(E)
Obs[P,E] = P x Ctrl[E]
```

The kernel `MORE` flag is evidence on the CQE. `StreamCompletion.More` reports route liveness. `CQEResult.BufferMore` reports remaining use of the selected buffer. The formal control case is `errMore`, and `Pi` selects the outcome-merge policy.

`Obs[P,E]` is a product: progress or acceptance evidence and control evidence remain independent. In particular, `Runtime.Send` may produce `Obs[acceptance,error](accepted(copy(data)), wouldBlock)`; the runtime owns retry of that accepted copy, and the caller must not submit it again.

## State retained across owner turns

Fix a deterministic workflow and its provider. Let `v(s)` be the information a proposed representation keeps from state `s`. Each owner turn consumes an input, emits an ordered list of primitive calls and reaches a successor. The following condition is necessary and sufficient for two states with the same view to agree on that trace and final view over every finite input sequence.

```text
v(s) = v(t),  step(s, i) = (s′, p),  step(t, i) = (t′, q)
    implies  p = q  and  v(s′) = v(t′)
```

On entry to cleanup, an empty frame makes no return call. The other three cases attempt `Message.Return`, `Record.Return`, or `Receipt.Return` according to the handle they own. A nonterminal frame with valid handles finishes that turn exactly when it holds no receipt or its receipt is ready. Thus an observer asking whether cleanup finishes needs fewer distinctions than code selecting the return method. The program counter can select that method exactly when all admitted states at that counter agree on the ownership case. The frame keeps the handle and the provider checks receipt readiness. [Checked workflow projection](../../proofs/README.md#workflow-state-and-cleanup) · [Go graph and recognizer](../../spec/workflow.md)

## Operation Surface

The operation row `Delta` covers one-shot requests, multishot accepts and receives, effects on an existing connection, effects that acquire a connection, and runtime policy. The [operation inventory](../refs/operation-surface.md) lists every exported carrier. Runtime policy steps effects and sessions, dispatches handler and timer events, and takes resources from closing through target settlement to synchronous fd close.

`Backend.Submit` returns a token for `PollAddOp`. `CancelOp` targets that token by `user_data`. `PollRemoveOp` removes the poll request by its original `user_data`. Cancellation by file descriptor belongs to `uring.AsyncCancelFD`.

## Core Terms

```text
Backend_submit :
  Gamma | Theta(buffer) |- submit(op) @ Backend : Token
  | Delta(submit) -> Theta(buffer_pending, token_pending)
  ; Mu(user_data = token)

Backend_complete :
  Gamma | Theta(buffer_pending, token_pending) |- complete(CQE) @ Backend : Completion
  | Delta(poll) -> Theta(buffer, token_consumed)
  ; Mu(CQE, CQE.user_data)
  ; Pi(backend_outcome_policy)
  where observation =
    Obs[completion_evidence,error](CQEResult(CQE), decode(CQE))

Stream_complete :
  Gamma | Theta(route_live, generation) |- complete(CQE) @ StreamBackend : StreamCompletion[CQEResult]
  | Delta(poll) -> Theta(route_live_or_retired)
  ; Mu(route_table[token] = generation)
  ; Pi(stream_route_policy)
  where observation =
    Obs[stream_completion_evidence,error](
      StreamCompletion(StreamCompletion.More, StreamCompletion.HasValue,
                       StreamCompletion.Value = CQEResult,
                       StreamCompletion.EventErr),
      ok)

Runtime_dispatch :
  Gamma | Theta(runtime_owned) |- dispatch(CQE) @ Runtime : Event
  | Delta(handler_event) -> Theta(runtime_owned')
  ; chi(ConnContext, RuntimeWorld)
  ; Mu(route_lookup(token) = runtime_route(kind, fd))
  ; Phi(exactly_once_terminal_release)

Runtime_retire :
  Gamma | Theta(fd, live_targets(fd)) |- retire(fd) @ Runtime : Unit
  | Delta(begin_resource_close, settle_inflight_target, synchronous_fd_close)
    -> Theta_without(fd, live_targets(fd))
  ; Mu(cancel_or_drain(live_targets(fd)), target_terminal_CQEs,
       synchronous_fd_close(fd))
  ; Phi(target_terminal_CQEs_consumed_before_fd_close,
        accepted_cancel_CQEs_consumed_before_Framed_or_ByteStream_connection_close,
        fd_not_reusable_before_close,
        unknown_token_not_dispatched)
```

## Laws

- **Effects and sessions.** An operation signature defines the request. A handler interprets it, middleware can intercept the event, and the runner records its execution. `RuntimeWorld` provides an observation. A local session supplies endpoint actions. The protocol owner supplies the payload encoding. Connection effects must match the ambient `ConnContext.Conn`. Acquisition needs a separate interpreter.
- **Completions.** On a shared ring, identify the owning poller and bound the queues between them. Deliver queued completions before waiting. A non-idle wait error returns immediately with zero completions. Preserve selected-buffer identity in `CQEResult`. `BufferMore` describes buffer consumption and `StreamCompletion.More` describes route liveness.
- **Retained input and output.** Bound copied per-connection state, accepted send bytes and records, and effect input queued in arrival order. Specify overload handling. `ErrSendQueueFull` rejects before copying and leaves retry with the caller. A successor suspension owns any direct receive bytes that survive `HandleData`. Cap a delegated message slice at its length to protect the suffix.
- **Binding and retirement.** Expose every runtime-aware handler through a public binding path and reject nil children. `Start` binds the context once. Settle each target before closing its descriptor and settle a listener’s accept routes before closing it. Retain live routes and backing across a drain timeout, defer descriptor reuse until synchronous close, and dispatch only for a live token.

## Middleware

```text
Middleware : Handler -> Handler
MiddlewareIdentity h = h
DataMiddleware f next = host_event_wrapper(Data, f, next)

AffineMiddleware =
  {m in Middleware |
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

host_wrap(event,next)
  -> next(event') may be called zero_or_more_times
  -> tail_after_next_belongs_to(next)

m in AffineMiddleware
  -> source_shallow_handler_correspondence(m)

m in HostOnlyMiddleware
  -> no_source_handler_correspondence_without_separate_proof
```

## Session

```text
Session(conn, endpoint) =
  Theta(conn_fd, endpoint)
  /\ Sigma(current_frontier(endpoint_role))
  /\ chi(ConnContext)
  /\ Mu(step_state)

session_progress =
  peer  -> step.Observe(chi, sess.Advance(endpoint, Sigma_0).next)
  local -> takt.AdvanceSuspension(reader, step.View(chi, Sigma_0))
  on success
  -> WithContext(chi')
  -> Runtime_event_frontier(Sigma_0 => Sigma_1)

session_control =
  ok -> advance(Sigma_0 => Sigma_1)
  /\ wouldBlock -> preserve(chi, Sigma_0)
  /\ local rejection -> discard(Sigma_0)
```

Session workflow controls endpoint state over connection events. It does not encode socket payloads.

## Outcome

The route rules below describe native completions. A generated workflow frame has its own progress observation. Its `Step` can return `ErrMore` after a local transition and needs another owner turn. [Workflow service](../../spec/service.md#resuming-a-finite-workflow)

```text
Ctrl[E] = ok | wouldBlock | errMore | fail(E)

ok != wouldBlock
ok != errMore
wouldBlock != errMore
wouldBlock != fail(E)

wouldBlock preserves retry authority and keeps logical work retryable
wouldBlock does not imply preservation of the concrete submission token
errMore requires a carrier for the live route and successor observations
StreamCompletion.More preserves route liveness
queue_first_polling ensures nonidle_poll_wait_error(E) is observed only on a zero-completion call
fail(E) /\ terminalPolicy(route,E,Pi,Phi) triggers terminal release
StreamCompletion.EventErr remains payload evidence and does not select fail(E)
```

Every backend and runtime path must preserve the outcome cases admitted by its surface through CQE decode, route lookup, handler dispatch, and effect resume. The `sess` transport admits only `nil` and `iox.ErrWouldBlock`; it treats `iox.ErrMore` as an unexpected dispatcher failure. Protocol duality and post-`Close` terminality are caller responsibilities rather than checks performed by `sess` or `urex`. Generic `takt.Loop` may resubmit a `wouldBlock` suspension and rejects completion-level `errMore` because it has no multishot route carrier.
