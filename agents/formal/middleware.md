# Middleware Projection

`urex` middleware is an ordered host endomorphism algebra over runtime event handlers. Its affine, no-escape subset admits a shallow-handler correspondence only when every zero-call branch supplies a terminal continuation-discharge proof.

## Carrier

```text
Middleware = Handler -> Handler
MiddlewareIdentity(h) = h
m.Left(n)(h) = m(n(h))
m.Right(o)(h) = o(m(h))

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

MessageBoundaryMiddleware in MultiCallMiddleware
FramerMiddleware in MultiCallMiddleware
```

## Source Correspondence

```text
source_shallow_correspondence(m) iff
  m in AffineMiddleware

wrap_affine(next)(event) =
  body(event, next)

zero_call_path requires zeroCallDischarge(m,event,next)
one_call_path consumes_next_once
tail_after_next_runs_under(next)
tail_after_next_not_rewrapped_by_current_middleware

multi_call_source_projection requires
  explicit_duplication_proof(Theta,Sigma,continuation,token)
  /\ no_automatic_source_shallow_correspondence
```

Both framing middlewares may emit several downstream data events from one raw data event. They are valid host middleware, but the exported behavior does not by itself establish source shallow-handler correspondence.

## Lobby placement

[`RequireEffects` and `PreferEffects`](../../lobby/policy.go) start with all their clauses on each evaluation. `kont.HandleExpr` drives the expression. The handler advances past a clause before forwarding the operation or returning its answer. If clauses run out, `kont` discards the continuation. This denies a requirement or contributes the maximum price to a preference. At each operation the continuation must be free of resource and session obligations.

For one fixed operation whose reply is the result, `RequireOp` and `PreferOp` select the first matching clause during installation. Each clause matches a concrete operation type. Roster changes preserve that type, so [`bound_operation`](../../proofs/Urex/Placement.lean) allows the same selection for every history, even if two matching clauses disagree. Evaluate the reply in the current candidate context. Every `History` advances on each committed change, including histories the query never reaches.

For coherent replies, [`shallow_test_iff`](../../proofs/Urex/Placement.lean) characterizes any test that rejects the fallback. The fully answered result must pass and its realized operation types must occur in order among the clauses. Admission and strict price improvement both satisfy this law.

The `cove.View` for `Policy.Cost` keeps the candidate fixed. A contribution below the ceiling passes the difference downstream. Reaching the ceiling ends that chain. [`limited_ranked`](../../proofs/Urex/Placement.lean) preserves the winner and saturated price. A first grant with no remaining competitor needs only its identity.

## Layer Invariants

Keep outcome classification with `iox`, suspension with `kont`, contextual meaning with `cove` and submission and polling with the runner. A middleware wrapper borrows runtime data for one call. Bound any per-connection copies, require positive admission capacity, limit the delegated slice’s capacity to the message length, and expose runtime-aware children for binding.

Classify the wrapper by how it uses `next`. The shallow correspondence requires at most one call, no escape and discharge of the continuation on each zero-call branch. A wrapper that invokes `next` more than once needs a separate proof that its authority can be duplicated.

`ServeMux` and `CombineHandlers` are product/fan-out surfaces over handlers, not wrapper composition.

When message and suffix bytes share backing storage, downstream delegation must satisfy `len(message_view) = cap(message_view)` so host writes during the call cannot alter undispatched input.

## Graph Ownership and State Retirement

```text
admitGraph(G,r) requires
  every_runtime_aware_owner_in(G) in {unbound, r}
  /\ stable_non_nil_pointer(custom_binder, child_provider, finalizer)
rejectGraph(G,r) -> bindings_unchanged /\ registrations_unchanged
bind(h,r) -> lifetime_owner(h)=r

beginClose(r,c,a)
  -> invoke_each_reachable_ConnFinalizer_once(c)
  -> optional_disconnect_delivery(c)
  -> settle_inflight_targets(c)
  -> close_fd(c)
  -> permit_admission(c,b)

retired_copied_state(c,a) cannot_contribute_to observations(c,b)
finalize_copied_state != release_kernel_request_backing
```

`RuntimeBinder.BoundRuntime` exposes the owner before graph mutation; `BindRuntime` records it after validation. A bound instance is not reusable in another runtime after shutdown. Graph registration retains a typed-pointer set and a finalizer slice; no reflection or new allocation is added to data dispatch. Finalizers own only their state and preserve active callback borrows. Both framers participate. Other protocols still require their declared events: finalization does not synthesize accept, written, or tick delivery through `CodeDispatcher`.
